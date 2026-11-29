# Модель компьютерного клуба

13 предметных таблиц и отдельный `audit_log`. Клиент бронирует место, играет, пополняет баланс и покупает товары. Источник схемы — [install.sql](../SQL_Scripts/install.sql).

```mermaid
erDiagram
    USERS ||--o{ RESERVATIONS : books
    USERS ||--o{ SESSIONS : plays
    USERS ||--o{ FOOD_ORDERS : orders
    USERS ||--o{ PAYMENTS : pays
    USERS ||--o{ BALANCE_TRANSACTIONS : owns_ledger
    USERS o|--o{ AUDIT_LOG : actor
    ZONES ||--o{ PLACES : contains
    ZONES ||--o{ TARIFFS : offers
    ZONES o|--o{ DISCOUNTS : limits
    PLACES ||--o| DEVICES : installed_computer
    PLACES ||--o{ RESERVATIONS : reserves
    PLACES ||--o{ SESSIONS : hosts
    TARIFFS ||--o{ SESSIONS : selected_tariff
    DISCOUNTS o|--o{ SESSIONS : selected_discount
    RESERVATIONS o|--o| SESSIONS : optional_booking
    SESSIONS o|--o{ FOOD_ORDERS : optional_game
    SESSIONS o|--o{ PAYMENTS : payment_target
    FOOD_ORDERS ||--o{ ORDER_ITEMS : contains
    PRODUCTS ||--o{ ORDER_ITEMS : sold_product
    FOOD_ORDERS o|--o{ PAYMENTS : payment_target
    PAYMENTS o|--o{ BALANCE_TRANSACTIONS : source
```

1:1 опционально со стороны места (`UNIQUE(devices.place_id)`); 1:M — зона и места; M:N — заказы и товары через `order_items`. `CHECK` выбирает цель платежа: сессия, заказ или пополнение без обеих ссылок. История допускает неуспешные попытки, частичный `UNIQUE` — только одну успешную/возвращённую оплату цели.

## Зависимости и 3НФ

Каждый PK определяет неключевые поля своей таблицы. Основные зависимости и альтернативные ключи:

| Таблица | PK → основные поля | Альтернативный ключ / условие |
|---|---|---|
| `users` | `user_id` → имя, email, хеш, статус, баланс | `lower(username)`, `lower(email)` |
| `zones` | `zone_id` → имя, описание, активность | `name` |
| `places` | `place_id` → зона, номер, статус | `(zone_id, place_number)` |
| `devices` | `device_id` → место, конфигурация, статус | `place_id`; `inventory_code` при наличии |
| `tariffs` | `tariff_id` → зона, имя, длительность, цена | `(zone_id, name, duration_minutes)` |
| `discounts` | `discount_id` → код, зона, величина, срок и условия | `upper(code)` |
| `reservations` | `reservation_id` → пользователь, место, интервал, статус | — |
| `sessions` | `session_id` → участники и ссылки, время, цена, статус | `reservation_id` при наличии |
| `products` | `product_id` → SKU, наименование, цена, остаток | `sku` |
| `food_orders` | `order_id` → пользователь, сессия, статус, даты | — |
| `order_items` | `order_item_id` → заказ, товар, количество, цена | `(order_id, product_id)` |
| `payments` | `payment_id` → пользователь, цель, сумма, способ, статус | `external_reference` при наличии |
| `balance_transactions` | `transaction_id` → пользователь, платёж, тип, сумма, остаток после | `(payment_id, transaction_type)` при наличии платежа |
| `audit_log` | `audit_id` → сущность/id, операция, время, инициатор, снимки | — |

Справочники отделены от операций, повторяющиеся позиции — отдельные строки. Это удерживает справочные отношения в 3НФ: имя зоны не повторяется в месте, характеристики компьютера — в брони. Операционные исключения: снимки цен сохраняют исторический счёт, баланс дублирует сумму проводок для быстрого чтения и блокировки, `balance_after` хранит исторический остаток. При наличии связанных ссылок дублирующиеся владелец, место и сумма проверяются триггерами. JSON-аудит хранит историю независимо от удаления исходной строки.

## Типы и ограничения

ID — `BIGINT`, деньги — `NUMERIC(12,2)`, время — `TIMESTAMPTZ`, бронь — полуоткрытый интервал `[начало, конец)`. `RESTRICT` защищает зависимую историю; позиции удаляются `CASCADE` только вместе с родительским заказом, события аудита сохраняются через `SET NULL` для удалённого инициатора. Для изменения ID используется `NO ACTION`: перенумерация бизнес-операциям не нужна.

- `EXCLUDE` не даёт двум действующим броням занять одно место в пересекающееся время. Частичные `UNIQUE` защищают активного пользователя и место от второй сессии.
- Блокировка места и `READ COMMITTED` согласуют решения по разным таблицам брони и сессии.
- Отложенные проверки связывают платёж с сессией/заказом и подписанной проводкой. Отрицательный баланс и повторная проводка запрещены.
- Триггеры меняют баланс и склад, защищают историю и пишут аудит. Go управляет транзакциями и формирует сообщения API, но не дублирует списание.
