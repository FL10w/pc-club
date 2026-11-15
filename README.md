# pc-club — рефакторинг на Repository Pattern

## Структура проекта

```
pc-club/
├── cmd/server/
│   ├── main.go              # точка входа, HTTP-сервер
│   ├── user_handlers.go     # HTTP-маршруты CRUD пользователей, баланса и истории
│   ├── product_handlers.go  # HTTP-маршруты товаров и пополнения склада
│   ├── order_handlers.go    # HTTP-маршруты заказов и истории пользователя
│   ├── audit_handlers.go    # защищённое чтение финансового аудита
│   ├── docs_handlers.go     # встроенные Swagger UI и OpenAPI
│   └── docs/                # openapi.json, HTML и локальные ресурсы Swagger UI
├── internal/
│   ├── config/config.go      # конфигурация БД, сервера и AUDIT_READ_TOKEN
│   ├── database/
│   │   ├── db.go             # интерфейс DB (пул/транзакция)
│   │   └── pool.go           # создание pgxpool + ожидание готовности БД
│   ├── di/container.go       # DI-контейнер, сборка зависимостей
│   ├── model/entities.go     # модели БД и составная модель OrderDetails
│   ├── repository/
│   │   ├── user_repository.go        # UserRepository
│   │   ├── audit_repository.go       # AuditRepository (audit_log)
│   │   ├── zone_repository.go        # ZoneRepository (zones/places/devices)
│   │   ├── tariff_repository.go      # TariffRepository (tariffs/discounts)
│   │   ├── session_repository.go     # SessionRepository (sessions/reservations)
│   │   ├── money_repository.go       # MoneyRepository (payments/balance_transactions/products/orders)
│   │   └── order_repository.go       # SQL заказов и позиций, реализация MoneyRepository
│   └── service/
│       ├── user_usecase.go           # CRUD пользователей, bcrypt, аудит, чтение баланса
│       ├── balance_usecase.go        # пополнение баланса, защита от повтора, история операций
│       ├── product_usecase.go        # CRUD товаров и управление остатками
│       ├── order_usecase.go          # создание, состав, просмотр и отмена неоплаченных заказов
│       ├── session_usecase.go        # бизнес-логика сессий
│       └── audit_usecase.go          # проверка фильтра и пагинации финансового аудита
├── SQL_Scripts/
│   ├── install.sql          # установка всей части B в новую пустую БД
│   ├── upgrade.sql          # повторяемое обновление существующей схемы
│   ├── create_comp_club.sql  # схема PostgreSQL, VIEW и MATERIALIZED VIEW
│   ├── demo_data.sql         # семенные данные
│   ├── reports.sql           # пять аналитических отчётов B09
│   ├── b09_update_revenue_view.sql # обновление аналитического MV существующей БД
│   ├── b10_routines.sql      # сверка баланса, корректировка и финансовая статистика
│   ├── b10_integrity.sql     # усиление финансовых триггеров
│   ├── b11_financial_audit.sql # финансовый аудит и защита журнала
│   ├── b12_performance.sql  # обоснованный индекс финансового аудита
│   ├── explain_queries.sql  # EXPLAIN ANALYZE важных SELECT-запросов
│   └── tests/b10_financial_tests.sql # SQL-проверки с откатом тестовых данных
├── docs/
│   ├── postgresql-performance.md # проверка индексов и измерения до/после
│   └── explain-analysis.json # фактические планы PostgreSQL и времена
└── theory/
    └── computer_club_schema.pdf  # ER-модель
```

## Принципы архитектуры

- **Repository Pattern**: `internal/repository/*` — только CRUD над БД, интерфейсы (`UserRepository` и т.д.).
- **Service/UseCase Layer**: `internal/service/*` — бизнес-логика (валидация, bcrypt, расчёт скидок), зависит от репозиториев, а не от pgx напрямую.
- **DI Container**: `internal/di/container.go` — единственный источник создания компонентов; зависимости передаются конструктором.
- **DB abstraction**: `internal/database.DB` — интерфейс, покрывающий `Query`/`QueryRow`/`Exec`/`Begin`, чтобы можно было подменить БД в тестах.
- **Transакции**: вызывающий код получает `database.DB` и может вызвать `Begin()` — слой репозиториев нейтрален к транзакциям.
- **Аудит**: SQL-триггеры B11 записывают события `payments` и `balance_transactions` в `audit_log` в той же транзакции. Go отдельно записывает события `users`, `sessions` и `food_orders`; повторных финансовых записей из Go нет. `tariffs`/`reservations`/`products`/`discounts` аудируются существующими триггерами `write_audit_log`. Секретные поля удаляются из новых JSON-снимков перед сохранением.

## Запуск

Команды ниже выполняются из корня проекта. Нужны Go из `go.mod`
(сейчас `1.26.8`), PostgreSQL и утилиты `createdb`/`psql` в PATH.
Проверки выполнялись на PostgreSQL `18.6`. В примерах используется роль
`postgres`; замените её своей ролью и вводите пароль при запросе `psql`.

1. Для **новой пустой базы**:
   ```bash
   createdb -h localhost -U postgres pcclub
   psql -h localhost -U postgres -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/install.sql
   ```
   `install.sql` создаёт основную схему, затем применяет B10 routines →
   B10 integrity → B11 audit → B12 performance. Повторно запускать установку
   поверх существующих таблиц нельзя.

   Для **существующей базы проекта** остановите сервер и вместо установки
   выполните повторяемое обновление:
   ```bash
   psql -h localhost -U postgres -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/upgrade.sql
   ```
   Порядок обновления: B06 → B09 → B10 routines → B10 integrity → B11 → B12.
   Таблицы с накопленными данными не пересоздаются. Оба драйвера используют
   `\ir`: вложенные пути разрешаются относительно SQL-файла.

   В свежую демонстрационную базу при необходимости **один раз** добавьте
   примеры данных:
   ```bash
   psql -h localhost -U postgres -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/demo_data.sql
   ```
   Go-сервер не выполняет миграции автоматически. Без обязательных триггеров
   B11 новая версия прекращает запуск с указанием применить SQL-обновление.
2. Настроить переменные окружения. Пример для PowerShell:
   ```powershell
   $env:POSTGRES_URL = 'postgres://user:pass@localhost:5432/pcclub?sslmode=disable'
   $env:BCRYPT_COST = '10'
   $env:SERVER_ADDR = ':8080'
   ```
   Файл `.env` автоматически не загружается. Подставьте свои данные PostgreSQL.
3. Запустить приложение:
   ```powershell
   go run ./cmd/server
   ```

Для отдельной сборки используйте `go build -o bin/server.exe ./cmd/server`
и `./bin/server.exe` в Windows; для другой ОС выберите соответствующее имя
исполняемого файла. При `SERVER_ADDR=:8080` документация доступна по адресу
`http://localhost:8080/swagger/`. Настройка чтения аудита через
`AUDIT_READ_TOKEN` описана в B11.

Подключение к PostgreSQL и проверка обязательных триггеров ограничены общим
ожиданием около 20 секунд; отдельное сетевое подключение — 5 секундами.
Ошибки пароля, отсутствующей базы или прав возвращаются без повторных попыток.
Если процесс уже собран, но сообщение `server listening` не появляется,
проверьте доступность PostgreSQL, например
`pg_isready -h ИМЯ_СЕРВЕРА -p 5432 -t 5`. Открытый TCP-порт сам по себе
не означает, что PostgreSQL отвечает на запросы протокола.

## B02: CRUD пользователей и просмотр баланса

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/users` | Создание, `201`, тело `{"user_id":7}`, заголовок `Location` |
| `GET` | `/api/users?limit=50&offset=0` | Список пользователей, `200` |
| `GET` | `/api/users/{id}` | Один пользователь, `200` |
| `PATCH` | `/api/users/{id}` | Частичное изменение, `200`, обновлённый пользователь |
| `DELETE` | `/api/users/{id}` | Удаление, `204`, без тела ответа |
| `GET` | `/api/users/{id}/balance` | `200`, тело `{"user_id":7,"balance":0}` |

Запросы создания и изменения принимают JSON-объект размером до 1 МиБ.
Неизвестные поля, значения `null`, несколько JSON-значений подряд и пустое
изменение `{}` отклоняются. При создании обязательны `username`, `email`,
`password`. При изменении разрешены `username`, `email`, `password`, `status`;
отсутствующие поля сохраняют прежние значения. Статус: `active` или `blocked`.
Баланс доступен только для чтения: поле `balance` в запросах создания и
изменения не принимается. Для пополнения используется отдельный маршрут B03.

Логин содержит от 1 до 50 символов после обрезки пробелов по краям. Email
проверяется по формату и ограничен 255 символами. Пароль содержит от 1 до 72
байт; сервис сохраняет его хеш bcrypt. Логин и email уникальны без учёта регистра.
Параметр `limit`: от 1 до 100, по умолчанию 50; `offset`: неотрицательное число,
по умолчанию 0. Список отсортирован по ID. Пустой список возвращается как `[]`.

Ответ пользователя содержит `user_id`, `username`, `email`, `balance`,
`status`, `created_at`, `updated_at`. Пароль и его хеш не возвращаются;
`updated_at` — дата или `null`.

Ошибки имеют JSON-формат `{"error":"описание"}`:

| Статус | Причина |
|---|---|
| `400` | Некорректный ID, JSON, параметры списка или пустое изменение |
| `404` | Пользователь не найден |
| `409` | Заняты логин/email или удалению мешают связанные записи |
| `422` | Недопустимое значение поля пользователя |
| `500` | Внутренняя ошибка; подробности записываются только в журнал сервера |

Удаление физическое. Внешние ключи PostgreSQL защищают связанные с
пользователем платежи, сессии и другие данные: в таком случае API вернёт
`409`, а пользователь сохранится. Чтобы отметить такого пользователя как
заблокированного, можно изменить `status` на `blocked`. Создание, изменение и удаление вместе
с соответствующей записью аудита выполняются в транзакции: при ошибке аудита
изменение пользователя откатывается. В аудит изменения попадают старые и
новые данные, в аудит удаления — старые данные.

Аутентификация и проверка прав в HTTP-маршрутах пока не реализованы. Поле
`status` хранит состояние пользователя; запрета доступа к этим маршрутам оно
не устанавливает.

### Проверка в PowerShell

В отдельном терминале при запущенном сервере:

```powershell
$base = 'http://localhost:8080/api/users'

# C: создать пользователя и получить его ID.
$body = @{ username = 'ivan.demo'; email = 'ivan.demo@example.com'; password = 'secret' } | ConvertTo-Json
$created = Invoke-RestMethod -Method Post -Uri $base -ContentType 'application/json' -Body $body
$userID = $created.user_id

# R: получить пользователя и список.
Invoke-RestMethod -Uri "$base/$userID"
Invoke-RestMethod -Uri "${base}?limit=10&offset=0"

# U: изменить только email, остальные поля сохранятся.
$patch = @{ email = 'ivan.new@example.com' } | ConvertTo-Json
Invoke-RestMethod -Method Patch -Uri "$base/$userID" -ContentType 'application/json' -Body $patch

# Посмотреть баланс.
Invoke-RestMethod -Uri "$base/$userID/balance"

# D: удалить пользователя без связанных записей.
Invoke-RestMethod -Method Delete -Uri "$base/$userID"

# После удаления этот запрос вернёт 404.
Invoke-RestMethod -Uri "$base/$userID"
```

Путь запроса: `user_handlers.go` читает HTTP-запрос и выбирает статус ответа,
`user_usecase.go` проверяет данные и управляет транзакцией/аудитом,
`user_repository.go` выполняет SQL через `database.DB`. Объекты соединяет
`internal/di/container.go`.

## B03: пополнение баланса с защитой от повторного платежа

```http
POST /api/users/5/balance/topups
Content-Type: application/json
Idempotency-Key: topup-2026-11-02-001

{"amount":500.00,"method":"card"}
```

`amount` — положительное JSON-число, до двух знаков после точки, максимум
`9999999999.99`. Строки (`"500"`), экспоненциальная запись (`5e2`), нулевая и
отрицательная сумма не принимаются. `method` — `cash` или `card`: это способ
оплаты, зарегистрированный сервером курсовой, без подключения к банковскому
платёжному шлюзу. Поле `balance` напрямую не изменяется через HTTP.

Обязательный заголовок `Idempotency-Key` — уникальный ключ **одного платежа**,
не более 150 символов. Удобно использовать UUID. Повтор запроса с тем же ключом,
пользователем, суммой и способом оплаты возвращает результат первого
пополнения и не зачисляет деньги второй раз. Значения `500` и `500.00` считаются
одной суммой. Для следующего платежа нужно создать новый ключ. Один и тот же
ключ с другой суммой, способом оплаты или пользователем возвращает `409`.

Первое пополнение возвращает `201`, повтор — `200`. Пример тела ответа:

```json
{
  "payment_id": 12,
  "transaction_id": 20,
  "user_id": 5,
  "amount": 500,
  "balance_after": 500,
  "replayed": false
}
```

При повторе возвращаются прежние идентификаторы и `balance_after` первого
платежа; `replayed` меняется на `true`. Если баланс позже изменился другой
операцией, его текущее значение можно получить через
`GET /api/users/5/balance`.

Платёж в `payments`, проводка в `balance_transactions` и аудит сохраняются
в одной транзакции. В B11 аудит платежа и проводки создают SQL-триггеры;
повторное пополнение новых записей аудита не добавляет.
Баланс обновляет существующий триггер PostgreSQL при
добавлении проводки. Поле `payments.external_reference` хранит ключ; уже
существующее уникальное ограничение защищает также от одновременных повторов
запроса. При ошибке транзакция откатывается целиком. Схему БД менять не нужно.

| Статус | Причина |
|---|---|
| `400` | Некорректный ID, JSON или отсутствующий/некорректный `Idempotency-Key` |
| `404` | Пользователь не найден |
| `409` | Ключ уже использован для другого платежа |
| `422` | Неподходящая сумма, способ оплаты или превышение предела баланса |
| `500` | Внутренняя ошибка, изменения откатываются |

### Проверка повторного запроса в PowerShell

Подставьте ID существующего пользователя. Выполняйте эти запросы до удаления
пользователя из примера B02: после появления платежа внешние ключи защищают
его от удаления.

```powershell
$userID = 5
$uri = "http://localhost:8080/api/users/$userID/balance/topups"
$paymentHeaders = @{ 'Idempotency-Key' = [guid]::NewGuid().ToString() }
$paymentBody = '{"amount":500.00,"method":"card"}'

# Первый запрос: зачисляет 500, replayed = false (HTTP 201).
Invoke-RestMethod -Method Post -Uri $uri -Headers $paymentHeaders -ContentType 'application/json' -Body $paymentBody

# Повтор с тем же ключом: ещё 500 не начисляются, replayed = true (HTTP 200).
Invoke-RestMethod -Method Post -Uri $uri -Headers $paymentHeaders -ContentType 'application/json' -Body $paymentBody

# Тот же ключ с другой суммой: HTTP 409, баланс не меняется.
Invoke-RestMethod -Method Post -Uri $uri -Headers $paymentHeaders -ContentType 'application/json' -Body '{"amount":700,"method":"card"}'

# Текущий баланс.
Invoke-RestMethod -Uri "http://localhost:8080/api/users/$userID/balance"

# Для нового платежа создайте новый ключ.
$paymentHeaders = @{ 'Idempotency-Key' = [guid]::NewGuid().ToString() }
```

## B04: оплата игровой сессии внутренним балансом

```http
POST /api/sessions
Content-Type: application/json

{"user_id":5,"place_id":1,"tariff_id":1,"duration_minutes":60,"payment_method":"balance"}
```

Стоимость сервер берёт из тарифа, а не из тела запроса. Для применения скидки
можно добавить `"discount_code":"VIP20"`, если она действует для выбранного
места и времени. Продолжительность должна совпадать с тарифом.

Если итоговая стоимость — 150, а баланс — 200, ответ будет `200` с телом
`{"session_id":17}`, баланс станет 50. Тот же запрос при балансе 100 вернёт
`422` с сообщением `недостаточно средств на балансе`: сессия, платёж, проводка
и аудит этого запуска не сохранятся. Поле `session_id` в ответе определяется БД.

В `StartSession` сначала начинается транзакция и блокируется строка
пользователя (`SELECT ... FOR UPDATE`). Затем проверяются пользователь,
отсутствие его активной сессии, место, тариф, скидка и достаточность средств.
Создаются сессия, успешный платёж `purpose='session', method='balance'`,
проводка `session_payment` с отрицательной итоговой суммой и аудит сессии.
Существующий триггер PostgreSQL обновляет баланс; Go не списывает деньги
повторно. Ошибка любого шага, включая подтверждение транзакции, откатывает
все записи и списание. Схему БД менять не требуется.

Одновременные запросы одного пользователя ждут освобождения его строки.
После успешного запуска второй запрос получит `409`: у пользователя уже есть
активная сессия. Поэтому повтор запроса не создаёт вторую активную сессию и
не списывает деньги повторно. Если первая сессия уже завершена, новый запуск
считается новой операцией. Идемпотентный ключ пополнения B03 к запуску сессии
не относится. Пополнения и запуски используют одинаковый порядок блокировок.

Для `cash` и `card` внутренний баланс не меняется и проводка списания не
создаётся. При нулевой итоговой цене, например после скидки 100%, сервер
автоматически сохраняет платёж `method='free', amount=0` без проводки.
Передавать `free` вручную не нужно.

Процентная скидка рассчитывается в целых копейках и сотых долях процента,
чтобы округление совпадало с PostgreSQL: при цене 0.29 и скидке 50% скидка
равна 0.15, а оплата — 0.14.

| Статус | Причина |
|---|---|
| `200` | Сессия создана и оплачена |
| `400` | Некорректные ID, длительность или JSON |
| `404` | Пользователь или тариф не найден |
| `409` | Уже есть активная сессия, место занято/забронировано или платёж уже существует |
| `422` | Недостаточно средств, пользователь заблокирован, место/тариф/скидка недоступны, неверная цена или способ оплаты |
| `500` | Внутренняя ошибка; изменения откатываются |

### Проверка B04 в PowerShell

Нужны действующий тариф и свободное место с работающим компьютером в его
зоне. Найти подходящие значения можно в PostgreSQL таким запросом:

```sql
SELECT p.place_id, t.tariff_id, t.duration_minutes, t.price
FROM places p
JOIN zones z ON z.zone_id = p.zone_id AND z.is_active
JOIN tariffs t ON t.zone_id = p.zone_id AND t.is_active
WHERE p.status = 'active'
  AND EXISTS (SELECT 1 FROM devices d WHERE d.place_id = p.place_id AND d.status = 'working')
  AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.place_id = p.place_id AND s.status = 'active')
  AND NOT EXISTS (
      SELECT 1 FROM reservations r
      WHERE r.place_id = p.place_id AND r.status IN ('pending', 'confirmed')
        AND tstzrange(r.starts_at, r.ends_at, '[)') &&
            tstzrange(CURRENT_TIMESTAMP, CURRENT_TIMESTAMP + make_interval(mins => t.duration_minutes), '[)')
  )
ORDER BY p.place_id, t.tariff_id;
```

При запущенном сервере подставьте результат запроса в четыре переменные:

```powershell
$base = 'http://localhost:8080'
$placeID = 1
$tariffID = 1
$durationMinutes = 60
$tariffPrice = [decimal]150.00

# Новый пользователь начинает с нулевым балансом.
$tag = [guid]::NewGuid().ToString('N').Substring(0, 8)
$userBody = @{ username = "b04-$tag"; email = "b04-$tag@example.com"; password = 'secret' } | ConvertTo-Json
$user = Invoke-RestMethod -Method Post -Uri "$base/api/users" -ContentType 'application/json' -Body $userBody
$userID = $user.user_id
$sessionBody = @{ user_id = $userID; place_id = $placeID; tariff_id = $tariffID; duration_minutes = $durationMinutes; payment_method = 'balance' } | ConvertTo-Json

# Средств нет: ожидается 422; сессия и списание не сохраняются.
try {
    Invoke-RestMethod -Method Post -Uri "$base/api/sessions" -ContentType 'application/json' -Body $sessionBody
} catch {
    Write-Host "Ожидается HTTP 422, получено:" ([int]$_.Exception.Response.StatusCode)
}

# Пополняем ровно на стоимость тарифа через B03.
$headers = @{ 'Idempotency-Key' = [guid]::NewGuid().ToString() }
$topupBody = @{ amount = $tariffPrice; method = 'card' } | ConvertTo-Json
Invoke-RestMethod -Method Post -Uri "$base/api/users/$userID/balance/topups" -Headers $headers -ContentType 'application/json' -Body $topupBody

# Успешная оплата: ответ с session_id, баланс становится 0.
Invoke-RestMethod -Method Post -Uri "$base/api/sessions" -ContentType 'application/json' -Body $sessionBody
Invoke-RestMethod -Uri "$base/api/users/$userID/balance"

# Повтор активной сессии: 409, повторного списания нет.
try {
    Invoke-RestMethod -Method Post -Uri "$base/api/sessions" -ContentType 'application/json' -Body $sessionBody
} catch {
    Write-Host "Ожидается HTTP 409, получено:" ([int]$_.Exception.Response.StatusCode)
}
```

Альтернатива для существующего пользователя через curl (подставьте свои ID):

```bash
curl -i -X POST http://localhost:8080/api/sessions \
  -H 'Content-Type: application/json' \
  -d '{"user_id":5,"place_id":1,"tariff_id":1,"duration_minutes":60,"payment_method":"balance"}'
```

### Тесты B04

Обычные тесты сервиса и HTTP-обработчика не требуют PostgreSQL:

```bash
go test ./...
go vet ./...
```

Интеграционные тесты отделены тегом `integration` и запускаются явно:

```powershell
$env:TEST_POSTGRES_URL = 'postgres://test_user:test_password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./internal/service -count=1 -v
```

Используйте отдельный тестовый экземпляр PostgreSQL. Роли нужны право
`CREATEDB` и возможность установки расширения `btree_gist`. Каждый тест
создаёт новую БД со случайным именем `pcclub_b04_*`, загружает в неё полную
схему и после проверки удаляет только эту БД. Таблицы базы из
`TEST_POSTGRES_URL` не изменяются. Без переменной эти тесты пропускаются.

Проверяются реальное списание, скидки и копейки, баланс до нуля, `cash`/`card`,
бесплатная сессия, повторные и конкурентные запросы, совместимость с B03 и
полный откат при ошибках платежа, проводки, аудита и commit.

## B05: история операций по балансу пользователя

```http
GET /api/users/5/transactions?limit=50&offset=0
```

Возвращает операции только указанного пользователя из существующей таблицы
`balance_transactions`. Порядок: `created_at DESC, transaction_id DESC` —
новые операции первыми; при одинаковом времени первой идёт операция с большим
ID. `limit` — от 1 до 100, по умолчанию 50. `offset` — неотрицательное число,
по умолчанию 0. Каждый параметр можно передать только один раз.

| Поле | Значение |
|---|---|
| `transaction_id` | ID операции |
| `user_id` | ID пользователя |
| `payment_id` | ID связанного платежа или JSON `null`, если связи нет |
| `transaction_type` | `topup`, `session_payment`, `order_payment`, `refund` или `adjustment` |
| `amount` | Сумма со знаком: положительная — зачисление, отрицательная — списание |
| `balance_after` | Сохранённый баланс после этой операции |
| `created_at` | Дата и время операции |

Пример ответа `200`:

```json
[
  {
    "transaction_id": 17,
    "user_id": 5,
    "payment_id": null,
    "transaction_type": "adjustment",
    "amount": 0.29,
    "balance_after": 300.29,
    "created_at": "2026-11-15T14:00:00Z"
  },
  {
    "transaction_id": 16,
    "user_id": 5,
    "payment_id": 13,
    "transaction_type": "session_payment",
    "amount": -200,
    "balance_after": 300,
    "created_at": "2026-11-15T13:00:00Z"
  },
  {
    "transaction_id": 15,
    "user_id": 5,
    "payment_id": 12,
    "transaction_type": "topup",
    "amount": 500,
    "balance_after": 500,
    "created_at": "2026-11-15T12:00:00Z"
  }
]
```

Суммы и `balance_after` читаются из таблицы без пересчёта и дополнительного
округления. Endpoint предназначен только для чтения: баланс, платежи и
проводки не меняются, запись аудита просмотра не создаётся. Для пользователя
без операций, а также для страницы за пределами списка возвращается `[]`.

| Статус | Причина |
|---|---|
| `200` | История операций или пустой массив `[]` |
| `400` | Некорректный ID, `limit` или `offset` |
| `404` | Пользователь не существует |
| `405` | Метод, изменяющий данные, вместо GET |
| `500` | Ошибка БД; ответ не содержит внутренних подробностей |

### Проверка B05

Подставьте ID существующего пользователя. После примеров B03/B04 здесь будут
видны пополнения с положительной суммой и списания за сессии с отрицательной.

```powershell
Invoke-RestMethod -Uri 'http://localhost:8080/api/users/5/transactions?limit=50&offset=0'

# Следующая страница по две операции.
Invoke-RestMethod -Uri 'http://localhost:8080/api/users/5/transactions?limit=2&offset=2'
```

```bash
curl -i 'http://localhost:8080/api/users/5/transactions?limit=50&offset=0'
```

Обычные тесты HTTP и сервиса: `go test ./...`. Проверки истории на реальной
PostgreSQL запускаются вместе с интеграционными тестами:
`go test -tags integration ./internal/service -count=1`. Используйте отдельный
тестовый экземпляр и `TEST_POSTGRES_URL`, как описано в разделе B04; тесты
работают в создаваемых ими изолированных БД.

Авторизация в B05 не добавлена. Перед реальным развёртыванием необходимо
ограничить доступ к истории: пользователь должен видеть собственные
операции, а доступ сотрудников должен проверяться по их правам.

## B06: CRUD товаров и складские остатки

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/products` | Создать товар: `201`, товар в JSON и заголовок `Location` |
| `GET` | `/api/products?limit=50&offset=0` | Список товаров: `200` |
| `GET` | `/api/products/{id}` | Товар и его текущий `stock_quantity`: `200` |
| `PATCH` | `/api/products/{id}` | Изменить переданные поля: `200`, обновлённый товар |
| `DELETE` | `/api/products/{id}` | Удалить товар: `204`, без тела ответа |
| `POST` | `/api/products/{id}/stock` | Пополнить склад: `200`, товар с новым остатком |

Ответ товара содержит `product_id`, `sku`, `name`, `category`, `description`,
`price`, `stock_quantity`, `is_active`, `created_at`, `updated_at`.
`description` — строка или JSON `null`; `updated_at` — дата или `null`.
Список включает активные и отключённые товары и упорядочен по ID.
Параметры списка: `limit` от 1 до 100, по умолчанию 50; `offset` от 0,
по умолчанию 0. Пустая страница возвращается как `[]`.

При создании обязательны `sku`, `name`, `category`, `price`.
`stock_quantity` необязателен и по умолчанию равен 0; `is_active` по умолчанию
равен `true`. SKU уникален с учётом регистра, как в существующей схеме БД.
Цена — от 0 до `9999999999.99`, не более двух знаков после точки; лишние
знаки отклоняются без округления. Начальный остаток неотрицательный.
Максимальный остаток — `2147483647` (тип PostgreSQL
`INTEGER`). Неизвестные поля, неправильные типы, JSON `null`, несколько
JSON-объектов подряд и тело размером больше 1 МиБ отклоняются.

`PATCH` принимает `sku`, `name`, `category`, `description`, `price`,
`is_active`. Пропущенные поля сохраняются; пустая строка `description`
устанавливает пустое описание. Пустой запрос `{}` отклоняется.
`stock_quantity` через `PATCH` не принимается: для увеличения остатка есть
отдельная операция, чтобы редактирование карточки не перезаписало склад.

Пример создания:

```http
POST /api/products
Content-Type: application/json

{"sku":"DRINK-001","name":"Вода 0.5 л","category":"Напитки","price":80.50,"stock_quantity":10}
```

Пополнение добавляет **положительное целое** `quantity` к текущему остатку:

```http
POST /api/products/7/stock
Content-Type: application/json

{"quantity":5}
```

Изменение выполняется атомарным SQL-сложением с проверкой предела, поэтому
одновременные пополнения не теряют зачисления. Отрицательные и нулевые
пополнения запрещены. Создание заказов и списание при их оплате описаны в
B07/B08; операция пополнения склада их не выполняет. Существующие триггеры
складского учёта сохранены. Аудит операций
с `products` выполняет существующий SQL-триггер в той же транзакции, поэтому
отдельная запись аудита из Go не создаётся.

Физическое удаление товара, на который ссылаются `order_items`, возвращает
`409`; товар и строки заказа сохраняются. Такой товар можно отключить:

```http
PATCH /api/products/7
Content-Type: application/json

{"is_active":false}
```

### Ограничение цены в существующей БД

Старая схема требовала `price > 0`. Для неотрицательной цены B06 разрешает
также 0. В новой схеме это уже учтено; в существующей базе один раз выполните
миграцию, изменяющую только проверку цены товара:

```bash
psql -d pcclub -f SQL_Scripts/b06_allow_zero_product_price.sql
```

Повторно выполнять весь `create_comp_club.sql` в рабочей базе не нужно.

| Статус | Причина |
|---|---|
| `200` | Просмотр, изменение, пополнение или список |
| `201` | Товар создан |
| `204` | Товар удалён |
| `400` | Некорректный ID, JSON, пагинация, неизвестное поле или пустой PATCH |
| `404` | Товар не найден |
| `409` | SKU занят, есть связанные строки заказа или превышен предел склада |
| `422` | Некорректные данные товара, цена, начальный остаток или количество пополнения |
| `500` | Внутренняя ошибка; подробности записываются только в журнал сервера |

### Проверка B06 в PowerShell

```powershell
$base = 'http://localhost:8080/api/products'
$sku = 'B06-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
$body = @{ sku = $sku; name = 'Water'; category = 'Drinks'; price = 80.50; stock_quantity = 10 } | ConvertTo-Json
$product = Invoke-RestMethod -Method Post -Uri $base -ContentType 'application/json' -Body $body
$productID = $product.product_id

# Товар и складской остаток, затем список.
Invoke-RestMethod -Uri "$base/$productID"
Invoke-RestMethod -Uri "${base}?limit=10&offset=0"

# Пополнение: остаток станет 15.
Invoke-RestMethod -Method Post -Uri "$base/$productID/stock" -ContentType 'application/json' -Body '{"quantity":5}'

# Изменение карточки и отключение товара.
Invoke-RestMethod -Method Patch -Uri "$base/$productID" -ContentType 'application/json' -Body '{"price":75,"is_active":false}'

# Удаление товара без связанных order_items.
Invoke-RestMethod -Method Delete -Uri "$base/$productID"
```

Проверки HTTP и сервисов: `go test ./...`. Проверки с настоящей PostgreSQL,
включая конкурентное пополнение, запускаются с `TEST_POSTGRES_URL` и тегом
`integration`, как в B04/B05. Они используют отдельные создаваемые тестовые
БД, а не рабочие данные.

## B07: заказы из нескольких товаров

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/orders` | Создать заказ: `201`, заказ с позициями и `Location` |
| `GET` | `/api/orders?limit=50&offset=0` | Список заказов с позициями: `200` |
| `GET` | `/api/orders/{id}` | Заказ, позиции и общая сумма: `200` |
| `GET` | `/api/users/{id}/orders?limit=50&offset=0` | Заказы только этого пользователя: `200` |
| `PATCH` | `/api/orders/{id}` | Изменить состав или примечание неоплаченного заказа: `200` |
| `DELETE` | `/api/orders/{id}` | Отменить неоплаченный заказ: `204` |

Создание принимает `user_id`, массив `items` и необязательное строковое
примечание `note`. В заказе должно быть от 1 до 100 позиций; в каждой —
положительные `product_id` и целое `quantity` от 1 до `2147483647`.
Один товар нельзя указывать несколько раз: передайте его общее количество
одной позицией. Пользователь и товары должны существовать, товары должны
быть активны, а запрошенное количество — не больше текущего остатка.

```http
POST /api/orders
Content-Type: application/json

{"user_id":5,"items":[{"product_id":7,"quantity":2},{"product_id":8,"quantity":1}],"note":"К компьютеру №3"}
```

Заказ создаётся со статусом `new`. Клиент не передаёт `unit_price`,
`total_amount`, `status` или `session_id`: цены сервер получает из товаров и
сохраняет в `order_items.unit_price`. Общая сумма рассчитывается в целых
копейках и не может превышать `9999999999.99`. Нулевая цена товара допустима.
Заказ и все позиции сохраняются в одной транзакции; ошибка любой позиции
или записи аудита откатывает операцию целиком.

**B07 проверяет наличие, но не резервирует товары.** Создание, изменение и
отмена заказа не уменьшают `stock_quantity`, не создают платежи и не меняют
баланс пользователя. Несколько неоплаченных заказов могут запрашивать одни и
те же остатки. Повторная проверка, оплата и атомарное списание выполняются
отдельным endpoint B08; операции создания и редактирования остаются без оплаты.

Пример ответа, если цены товаров — 80.50 и 40.25:

```json
{
  "order_id": 9,
  "user_id": 5,
  "session_id": null,
  "status": "new",
  "note": "К компьютеру №3",
  "created_at": "2026-11-15T12:00:00Z",
  "updated_at": "2026-11-15T12:00:00Z",
  "paid_at": null,
  "completed_at": null,
  "total_amount": 201.25,
  "items": [
    {
      "order_item_id": 20,
      "order_id": 9,
      "product_id": 7,
      "quantity": 2,
      "unit_price": 80.5,
      "created_at": "2026-11-15T12:00:00Z",
      "updated_at": "2026-11-15T12:00:00Z"
    },
    {
      "order_item_id": 21,
      "order_id": 9,
      "product_id": 8,
      "quantity": 1,
      "unit_price": 40.25,
      "created_at": "2026-11-15T12:00:00Z",
      "updated_at": "2026-11-15T12:00:00Z"
    }
  ]
}
```

Списки возвращают массив таких объектов, новые заказы первыми:
`created_at DESC, order_id DESC`. `limit` — от 1 до 100, по умолчанию 50;
`offset` — неотрицательный, по умолчанию 0. Параметры передаются по одному
разу. Пустой список — `[]`; отсутствующий пользователь в запросе его истории
даёт `404`.

### Изменение и отмена

`PATCH` разрешён только для `new` и `awaiting_payment`, если нет успешного
или возвращённого платежа этого заказа. В `items` передаётся **полный новый
состав**: отсутствующие товары удаляются, новые добавляются, количества
существующих меняются. Пустой состав запрещён.

```http
PATCH /api/orders/9
Content-Type: application/json

{"items":[{"product_id":7,"quantity":3},{"product_id":8,"quantity":2}]}
```

Сохранённые позиции сохраняют `unit_price` и свои идентификаторы, даже если
текущая цена товара изменилась. Для добавленных товаров фиксируется текущая
цена. Наличие и активность товаров проверяются заново. Можно изменить только
примечание: `{"note":"Новое примечание"}`; тогда состав и цены сохраняются.
Пустой PATCH, неизвестные поля, переданные клиентом цены, значения `null` и
некорректные JSON-типы отклоняются.

`DELETE` означает отмену: статус становится `cancelled`, заказ и его позиции
остаются доступны для просмотра и в истории пользователя. Это не физическое
удаление и не возврат денег. Повторная отмена, изменение оплаченного,
отменённого или завершённого заказа возвращают `409`. При изменении и отмене
строка заказа блокируется на время транзакции. Схема БД не меняется.

| Статус | Причина |
|---|---|
| `200` | Просмотр, список или изменение заказа |
| `201` | Заказ создан |
| `204` | Неоплаченный заказ отменён |
| `400` | Некорректные ID, JSON, пагинация, неизвестные поля или пустой PATCH |
| `404` | Пользователь, заказ или товар не найден |
| `409` | Заказ уже оплачен или его состояние запрещает изменение/отмену |
| `422` | Неверные позиции, неактивный товар, недостаточный остаток или превышение общей суммы |
| `500` | Внутренняя ошибка; подробности не передаются клиенту |

### Проверка B07 в PowerShell

Подставьте ID существующего пользователя. Пример создаёт два новых товара,
заказ, изменяет его состав и отменяет заказ; склад и баланс не списываются.

```powershell
$api = 'http://localhost:8080'
$userID = 5
$tag = [guid]::NewGuid().ToString('N').Substring(0, 8)
$body1 = @{ sku = "B07-WATER-$tag"; name = 'Water'; category = 'Drinks'; price = 80.50; stock_quantity = 10 } | ConvertTo-Json
$body2 = @{ sku = "B07-SNACK-$tag"; name = 'Snack'; category = 'Food'; price = 40.25; stock_quantity = 10 } | ConvertTo-Json
$p1 = Invoke-RestMethod -Method Post -Uri "$api/api/products" -ContentType 'application/json' -Body $body1
$p2 = Invoke-RestMethod -Method Post -Uri "$api/api/products" -ContentType 'application/json' -Body $body2

$body = @{ user_id = $userID; items = @(@{ product_id = $p1.product_id; quantity = 2 }, @{ product_id = $p2.product_id; quantity = 1 }) } | ConvertTo-Json -Depth 4
$order = Invoke-RestMethod -Method Post -Uri "$api/api/orders" -ContentType 'application/json' -Body $body
$orderID = $order.order_id
# total_amount = 201.25; статус new.
Invoke-RestMethod -Uri "$api/api/orders/$orderID"
Invoke-RestMethod -Uri "$api/api/orders?limit=10&offset=0"
Invoke-RestMethod -Uri "$api/api/users/$userID/orders?limit=10&offset=0"

$patch = @{ items = @(@{ product_id = $p1.product_id; quantity = 3 }, @{ product_id = $p2.product_id; quantity = 2 }) } | ConvertTo-Json -Depth 4
Invoke-RestMethod -Method Patch -Uri "$api/api/orders/$orderID" -ContentType 'application/json' -Body $patch
# total_amount = 322.00; остатки обоих товаров по-прежнему 10.
Invoke-RestMethod -Uri "$api/api/products/$($p1.product_id)"
Invoke-RestMethod -Uri "$api/api/products/$($p2.product_id)"

Invoke-RestMethod -Method Delete -Uri "$api/api/orders/$orderID"
# Заказ доступен со статусом cancelled.
Invoke-RestMethod -Uri "$api/api/orders/$orderID"
```

Пример через curl:

```bash
curl -i -X POST http://localhost:8080/api/orders \
  -H 'Content-Type: application/json' \
  -d '{"user_id":5,"items":[{"product_id":7,"quantity":2},{"product_id":8,"quantity":1}]}'
```

Проверки HTTP и сервиса запускаются через `go test ./...`. Интеграционные
проверки реальных ограничений, ценовых снимков и откатов запускаются с
`TEST_POSTGRES_URL` и тегом `integration`, как в B04–B06; рабочая база не
используется.

## B08: атомарная оплата заказа и списание склада

```http
POST /api/orders/9/pay
Content-Type: application/json

{"payment_method":"balance"}
```

`payment_method` обязателен: `cash`, `card` или `balance`. Сумму, статус и
цены клиент не передаёт. Сервер рассчитывает итог по сохранённым
`order_items.unit_price` и количествам, поэтому изменение текущей цены товара
после создания заказа не меняет сумму к оплате. Ответ `200` содержит заказ
в том же формате, что GET: `status="paid"`, заполненный `paid_at`, позиции
и `total_amount`.

Оплатить можно заказ в состоянии `new` или `awaiting_payment`, если для него
ещё нет успешного или возвращённого платежа. Отменённые, оплаченные и другие
закрытые заказы возвращают `409`. После оплаты B07 также запрещает изменение
состава и отмену через DELETE.

Все действия выполняются одной транзакцией PostgreSQL:

1. Сервер узнаёт владельца заказа, затем блокирует пользователя и заказ.
   После этого блокирует строки товаров по возрастанию ID, а затем позиции
   заказа, чтобы конкурирующие операции использовали одинаковый порядок блокировок.
2. Проверяются состояние заказа, активность товаров и достаточность остатков.
   Для `balance` также проверяется баланс заблокированного пользователя.
3. Создаётся успешный платёж с `purpose='order'` и выбранным способом оплаты.
4. Только для `balance` добавляется отрицательная проводка `order_payment`.
   Существующий триггер обновляет `users.balance`.
5. Заказ переводится в `paid`. Существующий
   `trg_update_stock_on_order_status` уменьшает складские остатки.
6. Подтверждается транзакция: SQL-триггеры B11 уже записали аудит платежа
   и, для `balance`, проводки; Go отдельно записывает изменение заказа.

Go не выполняет повторное обновление баланса или склада. Ошибка платежа,
проводки, триггера склада, аудита или подтверждения транзакции откатывает
связанные изменения. При нехватке денег или товаров заказ остаётся неоплаченным.
Для `cash` и `card` внутренний баланс не списывается и проводка кошелька не
создаётся; это регистрация оплаты в курсовом проекте без банковского шлюза.

Повторная оплата возвращает `409`. При одновременной оплате одного заказа
проходит только один запрос; остальные получают конфликт. Несколько заказов
могут конкурировать за один товар: после ожидания блокировки остаток
проверяется заново, поэтому второй платёж при нехватке товара вернёт `422`.
Уникальное ограничение успешного платежа заказа дополнительно защищает от
дубликатов. Начало создания заказа B07 также блокирует пользователя до
товаров, сохраняя совместимый порядок с оплатой и пополнением баланса.

Схема PostgreSQL не меняется. Её текущие правила разрешают нулевой платёж
`free` только для игровых сессий, поэтому заказ с общей стоимостью 0 нельзя
оплатить: сервер возвращает `422` без изменений. Нулевые цены отдельных
позиций допустимы, если общий итог заказа положительный. Метод `free`
в этом endpoint не поддерживается.

| Статус | Причина |
|---|---|
| `200` | Заказ оплачен, возвращён заказ со статусом `paid` |
| `400` | Некорректный ID, JSON, неизвестные поля или неверные типы |
| `404` | Заказ не существует |
| `409` | Заказ уже оплачен/закрыт, платёж уже существует или возник конфликт конкурентной операции |
| `422` | Неверный способ оплаты, недостаточно денег/товара, неактивный товар или нулевой итог |
| `500` | Внутренняя ошибка; подробности не передаются клиенту |

### Проверка B08 в PowerShell

При запущенном сервере пример создаёт нового пользователя, товары и заказ,
пополняет баланс на 250 и оплачивает заказ стоимостью 201.25:

```powershell
$api = 'http://localhost:8080'
$tag = [guid]::NewGuid().ToString('N').Substring(0, 8)
$userBody = @{ username = "b08-$tag"; email = "b08-$tag@example.com"; password = 'secret' } | ConvertTo-Json
$user = Invoke-RestMethod -Method Post -Uri "$api/api/users" -ContentType 'application/json' -Body $userBody
$userID = $user.user_id

$body1 = @{ sku = "B08-WATER-$tag"; name = 'Water'; category = 'Drinks'; price = 80.50; stock_quantity = 10 } | ConvertTo-Json
$body2 = @{ sku = "B08-SNACK-$tag"; name = 'Snack'; category = 'Food'; price = 40.25; stock_quantity = 10 } | ConvertTo-Json
$p1 = Invoke-RestMethod -Method Post -Uri "$api/api/products" -ContentType 'application/json' -Body $body1
$p2 = Invoke-RestMethod -Method Post -Uri "$api/api/products" -ContentType 'application/json' -Body $body2
$orderBody = @{ user_id = $userID; items = @(@{ product_id = $p1.product_id; quantity = 2 }, @{ product_id = $p2.product_id; quantity = 1 }) } | ConvertTo-Json -Depth 4
$order = Invoke-RestMethod -Method Post -Uri "$api/api/orders" -ContentType 'application/json' -Body $orderBody
$orderID = $order.order_id

$headers = @{ 'Idempotency-Key' = [guid]::NewGuid().ToString() }
Invoke-RestMethod -Method Post -Uri "$api/api/users/$userID/balance/topups" -Headers $headers -ContentType 'application/json' -Body '{"amount":250,"method":"card"}'
Invoke-RestMethod -Method Post -Uri "$api/api/orders/$orderID/pay" -ContentType 'application/json' -Body '{"payment_method":"balance"}'

# paid; баланс 48.75; остатки товаров 8 и 9.
Invoke-RestMethod -Uri "$api/api/orders/$orderID"
Invoke-RestMethod -Uri "$api/api/users/$userID/balance"
Invoke-RestMethod -Uri "$api/api/products/$($p1.product_id)"
Invoke-RestMethod -Uri "$api/api/products/$($p2.product_id)"
Invoke-RestMethod -Uri "$api/api/users/$userID/transactions?limit=50&offset=0"

# Повторная оплата: ожидается 409, повторного списания нет.
try {
    Invoke-RestMethod -Method Post -Uri "$api/api/orders/$orderID/pay" -ContentType 'application/json' -Body '{"payment_method":"balance"}'
} catch {
    Write-Host 'Ожидается HTTP 409, получено:' ([int]$_.Exception.Response.StatusCode)
}
```

Для наличных или карты создайте новый неоплаченный заказ и передайте
`{"payment_method":"cash"}` или `{"payment_method":"card"}`. Для проверки
нехватки денег вызовите оплату `balance` до пополнения нового пользователя:
ожидается `422`, баланс и склад останутся прежними.

Пример через curl (подставьте ID неоплаченного заказа):

```bash
curl -i -X POST http://localhost:8080/api/orders/9/pay \
  -H 'Content-Type: application/json' \
  -d '{"payment_method":"balance"}'
```

Обычные проверки: `go test ./...`. Проверки реальных триггеров, откатов и
конкурентных оплат: `go test -tags integration ./... -count=1` с отдельным
тестовым PostgreSQL и `TEST_POSTGRES_URL`, как в предыдущих разделах.

## B09: SQL-отчёты, VIEW и MATERIALIZED VIEW

`SQL_Scripts/reports.sql` содержит пять отдельных SELECT-запросов. Их можно
выполнить вместе через `psql` или по одному в SQL-редакторе:

| № | Отчёт | Назначение |
|---|---|---|
| 1 | Выручка клуба по дням | Итоги по всем сессиям и заказам, число оплат и возвратов, средний чек |
| 2 | Выручка клуба по месяцам | Месячные итоги из дневных данных без повторного учёта платежей |
| 3 | Выручка игровых сессий | Разбивка по зоне, тарифу и способу оплаты, средний чек и длительность |
| 4 | Выручка от товаров | Оплаченные заказы по дням и способам оплаты; каждая оплата считается один раз |
| 5 | Самые продаваемые товары | Место по проданному количеству, число заказов, возвраты, выручка и доля продаж |

Дневной и месячный отчёты возвращают `gross_payment_count` — число
первоначально успешных оплат, `payment_count` — число оплат без возврата,
`refunded_payment_count` — число возвращённых платежей. Денежные поля:
`gross_revenue_amount` — сумма первоначальных продаж,
`refunded_revenue_amount` — сумма полных возвратов,
`revenue_amount` — выручка после возвратов. `average_payment_amount`
рассчитывается только по оплатам без возврата; при их отсутствии это `NULL`.
Средний чек периода считается по общей сумме и количеству оплат, а не как
среднее средних чеков дней или способов оплаты.

В отчёте товаров `gross_quantity` включает все первоначальные продажи,
`refunded_quantity` — возвращённые количества, `sold_quantity` — количества
без возврата. `order_count` считает разные оплаченные заказы с данным товаром.
CTE агрегирует позиции до ранжирования, `HAVING` исключает товары без продаж
после возвратов, `DENSE_RANK` присваивает одинаковое место при одинаковом
количестве. Средняя цена единицы взвешена по количеству. Названия и SKU берутся
из текущего каталога, суммы — из сохранённых `order_items.unit_price`.
Отключённые товары не исчезают из истории продаж.

### Правила расчёта выручки

Источником являются платежи с `purpose IN ('session','order')`, статусом
`succeeded` или `refunded` и заполненным `paid_at`. Статусы `pending`,
`failed`, `cancelled`, неоплаченные заказы и неоплаченные сессии не дают
выручку. Сумма `refunded` показывается в первоначальных продажах и целиком
вычитается как возврат. Схема хранит только полный возврат платежа; частичные
возвраты эти отчёты не моделируют.

Пополнение `purpose='topup'` не считается продажей. Оплата с внутреннего
баланса учитывается в момент оплаты сессии или заказа, как и `cash`/`card`.
Проводки `balance_transactions` повторно не суммируются. Бесплатная сессия
`method='free'` входит в число оплат, но даёт нулевую выручку. Например,
пополнение на 500 и последующая оплата с баланса на 200 дают выручку 200,
а не 700. Возврат этой оплаты уменьшает её до 0.

Календарные дни и месяцы определяются в `Europe/Moscow` независимо от
`TimeZone` подключения. Период продажи определяется исходным `paid_at`.
При возврате пересчитывается именно исходный период продажи: это анализ
продаж с учётом текущего состояния платежа, а не движение денег по дате
возврата. Общего надёжного поля даты возврата для всех способов оплаты в
текущей схеме нет; `updated_at` для этого не используется.

### Существующие представления

| Объект | Содержимое |
|---|---|
| `v_active_sessions` | Сессии со статусом `active`, пользователь, место, зона, тариф и сохранённые цены сессии |
| `v_order_totals` | Все заказы с итогом по сохранённым ценам позиций и суммарным количеством; пустой заказ даёт 0 |
| `mv_daily_revenue` | Дневные суммы продаж и возвратов по назначению платежа и способу оплаты |

Обычные VIEW читают актуальные таблицы при каждом запросе. Они проверены и
сохранены без изменения: сумма неоплаченного заказа в `v_order_totals`
описывает его состав, но сама по себе не является выручкой. Для выручки
используются платежи. `mv_daily_revenue` доработан с сохранением имени и
первых пяти полей; добавлены показатели первоначальных продаж и возвратов.
Его уникальный индекс остаётся на `(revenue_date, purpose, method)`.

Отчёты 1–2 используют сохранённый снимок MV, отчёты 3–5 — текущие таблицы.
После новых оплат или возвратов сначала обновите MV, чтобы сравнивать итоги.
Сам `reports.sql` не обновляет MV и не меняет платежи, остатки или баланс.

### Установка, обновление и запуск B09

Новая база получает объекты B09 из `create_comp_club.sql`. Для уже
существующей базы один раз примените обновление аналитического MV:

```bash
psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/b09_update_revenue_view.sql
```

Скрипт заменяет только `mv_daily_revenue` и восстанавливает его уникальный
индекс. Таблицы и данные продаж не меняются; пересоздавать всю схему не нужно.

Затем обновите снимок и запустите все пять отчётов:

```bash
psql -v ON_ERROR_STOP=1 -d pcclub -c "REFRESH MATERIALIZED VIEW public.mv_daily_revenue;"
psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/reports.sql
```

Эти команды одинаково доступны в PowerShell и в обычном терминале при наличии
`psql` в PATH. Подставьте свою базу, пользователя и параметры подключения.
Для обновления нужна роль с правом обновления MV; для отчётов — права SELECT.
Для отдельного просмотра представлений:

```sql
SELECT * FROM public.v_active_sessions ORDER BY session_id;
SELECT * FROM public.v_order_totals ORDER BY order_id;
SELECT * FROM public.mv_daily_revenue ORDER BY revenue_date, purpose, method;
```

При необходимости обновления без блокировки обычного чтения используйте:

```sql
REFRESH MATERIALIZED VIEW CONCURRENTLY public.mv_daily_revenue;
```

Этот вариант требует уже заполненный MV и подходящий уникальный индекс
без WHERE, который создаётся схемой/обновлением. Обновления не происходят
автоматически: запускать REFRESH нужно после изменений или по отдельному
расписанию. После обновления из другого подключения результат виден после
его COMMIT.

SQL-проверки на отдельной PostgreSQL запускаются с `TEST_POSTGRES_URL` и
тегом `integration`, как в предыдущих разделах:

```bash
go test -tags integration ./internal/service -count=1
```

Они проверяют статусы платежей, возвраты, отсутствие двойного учёта,
сохранённые цены товаров, календарные границы и обновление MV.

## B10: хранимые функции, процедура и финансовые триггеры

Дополнительные объекты написаны на PL/pgSQL. `b10_routines.sql` добавляет
сверку баланса, административную корректировку и текущую статистику.
`b10_integrity.sql` усиливает существующие триггеры и добавляет проверку
соответствия баланса проводкам. Новые таблицы не создаются.

### Установка B10

Для новой базы порядок установки приведён в разделе «Запуск»: основная
схема, затем `b10_routines.sql`, затем `b10_integrity.sql`.
Для существующей базы с B02–B09 выполните только два новых скрипта:

```bash
psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/b10_routines.sql
psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/b10_integrity.sql
```

Каждый скрипт выполняется в своей транзакции `BEGIN`/`COMMIT` и допускает
повторное применение. Таблицы и накопленная история не пересоздаются.
Ошибки `psql` останавливают выполнение благодаря `ON_ERROR_STOP`.

### Функции и процедура

| Объект | Параметры | Назначение |
|---|---|---|
| `assert_user_balance` | `p_user_id BIGINT` | Проверяет существование пользователя и равенство текущего баланса сумме его проводок. Возвращает `VOID`, при нарушении выдаёт ошибку. Данные не изменяет. |
| `adjust_user_balance` | `p_user_id BIGINT`, `p_amount NUMERIC`, `p_expected_balance NUMERIC`, `p_reason TEXT`, `p_actor_user_id BIGINT DEFAULT NULL` | Процедура административной корректировки: блокирует пользователя, сверяет баланс, создаёт проводку `adjustment` и запись в `audit_log` в одной транзакции. |
| `get_financial_statistics` | `p_from TIMESTAMPTZ`, `p_to TIMESTAMPTZ` | Возвращает текущие показатели платежей за полуоткрытый интервал `[p_from, p_to)` с группировкой по назначению и способу оплаты. Данные не изменяет. |

Для корректировки сумма должна быть ненулевой, конечной, с точностью до
копейки и помещаться в `NUMERIC(12,2)`. Положительная сумма увеличивает
баланс, отрицательная уменьшает; уйти ниже нуля нельзя. Ожидаемый баланс
обязателен, причина — от 1 до 500 символов без крайних пробелов.
Необязательный `p_actor_user_id` ссылается на существующего пользователя.

```sql
-- Замените 5 на ID существующего пользователя.
SELECT public.assert_user_balance(5);
SELECT balance FROM public.users WHERE user_id = 5;

-- Пример для случая, когда прочитанный баланс равен 250.00.
BEGIN;
CALL public.adjust_user_balance(5, -10.00, 250.00, 'Корректировка ошибочного начисления');
SELECT public.assert_user_balance(5);
COMMIT;
```

Проверка `p_expected_balance` защищает от устаревших и одновременно
отправленных корректировок: после первой успешной операции повтор с тем же
ожидаемым балансом завершится ошибкой `40001`. Это не постоянный ключ
идемпотентности: если позднее баланс снова станет прежним, такой вызов
может выполниться. После конфликта нужно перечитать баланс и проверить
необходимость корректировки.

Процедура не выполняет `COMMIT`: её можно объединять с другими действиями
в транзакции вызывающего кода. При ошибке проводки или аудита весь вызов
откатывается. Баланс изменяет существующий триггер проводок.

```sql
SELECT * FROM public.get_financial_statistics(
    '2026-11-01T00:00:00+03:00',
    '2026-12-01T00:00:00+03:00'
);
```

Статистика возвращает `purpose`, `method`, `gross_payment_count`,
`refunded_payment_count`, `gross_revenue_amount`,
`refunded_revenue_amount`, `revenue_amount`. Учитываются только оплаты
сессий и заказов со статусами `succeeded` и `refunded`. Пополнения
внутреннего баланса и сами проводки в выручку не входят. Как в B09,
возврат уменьшает выручку исходного периода `paid_at`; это не отчёт о
движении денег по дате возврата. Функция читает таблицы напрямую и не
требует обновления `mv_daily_revenue`.

### Проверенные и усиленные триггеры

Триггерные функции не принимают пользовательские параметры: PostgreSQL
передаёт им изменяемые строки и контекст операции автоматически.

| Триггер / функция | Результат проверки B10 |
|---|---|
| `trg_apply_balance_transaction` / `apply_balance_transaction()` | Блокировка пользователя выполняется до проверки повторной проводки. Повтор платежа вызывает `23505` даже при `ON CONFLICT DO NOTHING`, поэтому баланс не меняется без новой проводки. Сохраняются проверки владельца, типа, суммы платежа и достаточности средств. `NaN` запрещён. |
| `trg_update_stock_on_order_status` / `update_stock_on_order_status()` | Остатки изменяются атомарными SQL-операциями; товары обрабатываются по `product_id`, в том числе при возврате. Нехватка товара откатывает все связанные изменения. Повтор статуса `paid` повторно склад не списывает. |
| `trg_require_balance_ledger_for_payment` / `require_balance_ledger_for_payment()` | Существующая отложенная проверка сохранена: пополнения, оплаты с баланса и возвраты должны иметь соответствующие проводки к завершению транзакции. |
| `trg_protect_payment_history` / `protect_payment_history()` | Сохранён запрет изменения финансовых полей обработанного платежа и некорректных переходов статуса. Добавлен запрет удаления обработанных платежей; удалить можно только `pending`. |
| `trg_validate_payment_owner` / `validate_payment_owner()` | Сохраняется проверка владельца и стоимости сессии/заказа; добавлен запрет `NaN` в сумме платежа. |
| `trg_require_user_balance_ledger` / `require_user_balance_ledger()` | Новый отложенный триггер после создания пользователя или изменения `balance` вызывает `assert_user_balance()` для конечного состояния транзакции. Баланс должен равняться сумме проводок. |

Прямая запись в `users.balance` без соответствующей проводки теперь
отклоняется при завершении транзакции. Существующий метод репозитория
`UpdateBalance` сервисами не вызывается; для исправления баланса используйте
процедуру, а для пополнения и оплаты — существующий API.

Финансовые ограничения оставляйте отложенными до завершения всех связанных
действий: триггер сначала изменяет баланс, затем вставляется сама проводка.
`SET CONSTRAINTS ALL IMMEDIATE` можно использовать как точку проверки
после выполнения всего набора изменений, перед `COMMIT`.

Go-сервисы по-прежнему организуют пополнение и оплату в одной транзакции,
а SQL-триггеры изменяют баланс и склад. Дополнительных SQL-реализаций
оплаты поверх Go не добавлено. В текущей версии B11 аудит платежей и
проводок выполняют SQL-триггеры. Процедура корректировки передаёт им
известного автора и причину; собственная резервная запись процедуры
используется только без триггера B11 и не дублирует уже созданное событие.

| SQLSTATE | Значение |
|---|---|
| `22023` | Некорректные аргументы процедуры или функции. |
| `P0002` | Пользователь не найден. |
| `23514` | Нарушение финансового ограничения: недостаточно средств/товара, отсутствует проводка, баланс расходится с историей или запрещено изменение платежа. |
| `23505` | Повторная проводка или нарушение существующего уникального ограничения платежей. |
| `40001` | Ожидаемый баланс устарел либо PostgreSQL обнаружил конфликт сериализации. |

Остальные ошибки ограничений PostgreSQL также передаются вызывающему
коду и приводят к откату операции. Существующее преобразование ошибок
в HTTP-ответы B02–B09 сохраняется.

### Проверка B10

SQL-тесты запускаются только в отдельной тестовой базе с установленной
схемой и обоими скриптами B10:

```bash
psql -v ON_ERROR_STOP=1 -d pcclub_test -f SQL_Scripts/tests/b10_financial_tests.sql
```

Тестовый скрипт использует `BEGIN`/`ROLLBACK`: его данные не сохраняются.
Он проверяет успешные операции, повторные платежи и проводки,
недостаточный баланс, нехватку товара, возврат, откат связанных изменений,
финансовую статистику и запрет изменения истории.

Go-проверки SQL-объектов, повторной установки и конкурирующих корректировок:

```powershell
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./internal/service -run TestB10 -count=1
go test ./...
```

Для интеграционных тестов нужна отдельная PostgreSQL и роль с `CREATEDB`.
Каждый тест создаёт и удаляет собственную случайно названную базу;
схема в базе из строки подключения не изменяется.

## B11: аудит финансовых операций

`SQL_Scripts/b11_financial_audit.sql` добавляет обязательный аудит в
существующую таблицу `audit_log`. Для базы с B02–B10 примените обновление
перед запуском новой версии сервера:

```bash
psql -v ON_ERROR_STOP=1 -d pcclub -f SQL_Scripts/b11_financial_audit.sql
```

Скрипт выполняется в транзакции и допускает повторное применение. Он также
обновляет `adjust_user_balance`, поэтому повторно устанавливать B10 для
обновления B11 не требуется. Установка не создаёт записи о прошлых операциях
и не переписывает накопленный журнал.

При запуске DI-контейнер вызывает `AuditRepository.VerifyFinancialAudit()`:
проверяет наличие и включённое состояние пяти триггеров B11, их функции
и типы событий. Если миграция отсутствует или обязательный триггер отключён,
сервер закрывает созданный пул и прекращает запуск с указанием применить
`SQL_Scripts/b11_financial_audit.sql`. Финансовые операции без обязательного
аудита новая версия сервера не начинает обслуживать.

### Какие события сохраняются

| Операция | События финансового аудита |
|---|---|
| Пополнение баланса | `payments INSERT` и `balance_transactions INSERT` с типом `topup` |
| Оплата игровой сессии | `payments INSERT`; при оплате с баланса также проводка `session_payment` |
| Оплата заказа | `payments INSERT`; при оплате с баланса также проводка `order_payment` |
| Возврат существующими SQL-операциями | `payments UPDATE` со старым и новым статусом; для кошелька также проводка `refund` |
| Изменение статуса платежа | `payments UPDATE` с JSON-снимками до и после изменения |
| Корректировка баланса | `balance_transactions INSERT` с типом `adjustment` и причиной корректировки |
| Удаление ожидающего платежа | `payments DELETE`; обработанные платежи по-прежнему защищены B10 |

`trg_audit_payments` и `trg_audit_balance_transactions` вызывают
`write_financial_audit()`. Платёж и проводка — разные события с разными
сущностями и идентификаторами. Go больше не добавляет вторую запись о том
же платеже. Существующие записи Go о сессии или состоянии заказа сохраняются
как отдельные события этих сущностей.

Аудит выполняется в транзакции основной операции. Если обязательная запись
аудита не вставляется, платёж, баланс, проводки и складские изменения этой
операции откатываются. Повтор пополнения с прежним `Idempotency-Key` не
добавляет событий. Повторная оплата заказа отклоняется; изменение платежа,
при котором меняется только `updated_at`, также не создаёт событие.

Каждая запись содержит `audit_id`, `entity_name`, `entity_id`, `operation`,
`old_data`, `new_data`, `actor_user_id` и `changed_at`. JSON-снимки возвращаются
объектами: у `INSERT` `old_data = null`, у `DELETE` `new_data = null`.
У проводки `new_data` дополнительно содержит точные `balance_before` и
`balance_after`. Суммы сохраняются средствами PostgreSQL `NUMERIC`.

Если действующий пользователь известен, доверенный SQL-код задаёт его
только для текущей транзакции:

```sql
BEGIN;
SELECT set_config('app.user_id', '7', true);
-- Финансовые SQL-действия выполняются здесь.
COMMIT;
```

Владелец кошелька сам по себе не доказывает, кто выполнил действие. При
отсутствии подтверждённого автора финансовые триггеры сохраняют
`actor_user_id = null`. Процедура `adjust_user_balance(..., p_actor_user_id)`
передаёт известного автора и причину своим триггерам, затем восстанавливает
прежние значения `app.user_id` и `app.audit_reason`.

### Защита журнала и содержимого

`protect_audit_history()` запрещает прямые `UPDATE`, `DELETE` и `TRUNCATE`
журнала с SQLSTATE `42501`. Допускается только штатное обнуление ссылки
`actor_user_id` внешним ключом `ON DELETE SET NULL`, когда сам автор удалён;
остальные поля исторической записи сохраняются.

`prepare_audit_entry()` очищает новые снимки перед вставкой.
`sanitize_audit_data()` рекурсивно удаляет ключи паролей, хешей паролей,
токенов, секретов, `Authorization` и API-ключей. `financial_audit_data()`
оставляет в финансовых снимках только разрешённые поля: идентификаторы,
суммы, типы, статусы, время, балансы и причину корректировки.
`external_reference` платежа в журнал новых событий не попадает.
Свободный текст причины должен содержать описание корректировки без секретов.
Санитайзер удаляет секретные ключи JSON; он не распознаёт все возможные
секретные значения внутри произвольного свободного текста.

При чтении финансовых записей применяется тот же список разрешённых полей,
включая старые записи до B11. Если в старой базе уже были секретные значения,
они не выдаются этим API, но физически остаются в исходных строках и доступны
роли с прямым доступом к БД. Миграция не удаляет их из защищённой истории.

### API просмотра

```http
GET /api/audit?entity_name=payments&limit=50&offset=0
Authorization: Bearer <AUDIT_READ_TOKEN>
```

`entity_name` необязателен: без него возвращаются только финансовые сущности
`payments` и `balance_transactions`. Допустим один из этих двух фильтров.
Сортировка — `changed_at DESC, audit_id DESC`. `limit`: от 1 до 100,
по умолчанию 50; `offset`: от 0, по умолчанию 0. Пустая страница — `[]`.

По умолчанию маршрут отключён и возвращает `404`. Чтобы включить чтение,
задайте серверу `AUDIT_READ_TOKEN`: минимум 32 печатных ASCII-символа без
пробелов и управляющих символов. Некорректное непустое значение останавливает
загрузку конфигурации; сообщение об ошибке не содержит сам токен. Это отдельный
административный токен для чтения финансового журнала; полноценная
авторизация пользователей остальных маршрутов в B11 не добавляется.
Токен принимается только в заголовке `Authorization: Bearer ...`, сравнивается
за постоянное время и не передаётся в URL. Ответы имеют
`Cache-Control: no-store`. В реальном развёртывании используйте HTTPS или
закрытый доверенный канал до сервера.

Перед запуском сервера в PowerShell можно создать случайный токен:

```powershell
$auditTokenBytes = New-Object byte[] 32
$auditRandom = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$auditRandom.GetBytes($auditTokenBytes)
$auditRandom.Dispose()
$env:AUDIT_READ_TOKEN = [Convert]::ToBase64String($auditTokenBytes)
go run ./cmd/server
```

Клиентскому терминалу передайте то же значение `AUDIT_READ_TOKEN` через
средство хранения секретов. Запрос не выводит сам токен:

```powershell
$auditHeaders = @{ Authorization = "Bearer $env:AUDIT_READ_TOKEN" }
Invoke-RestMethod -Method Get `
  -Uri 'http://localhost:8080/api/audit?entity_name=payments&limit=50&offset=0' `
  -Headers $auditHeaders
```

| Статус | Причина |
|---|---|
| `200` | Страница финансового аудита или `[]` |
| `400` | Некорректная сущность, пагинация или повтор параметра |
| `401` | При включённом API токен отсутствует или неверен |
| `404` | Чтение аудита отключено конфигурацией |
| `405` | Для авторизованного запроса используется метод, отличный от GET |
| `500` | Внутренняя ошибка без деталей БД в ответе |

### Проверка B11

```powershell
go test ./...
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./internal/service -run TestAudit -count=1
go test -tags integration ./... -count=1
```

Интеграционные тесты используют отдельную PostgreSQL и создают для каждого
теста собственную случайно названную базу, которую затем удаляют. В рабочую
базу схему и тестовые данные загружать не требуется. Проверки охватывают
успешные операции, отсутствие дублей, снимки до/после, автора, очистку
секретных полей, запрет изменения журнала, фильтрацию, пагинацию и откат при
ошибке обязательного аудита. HTTP-тесты отдельно проверяют отключённый маршрут,
проверку токена, JSON-объекты/`null`, методы и безопасные ответы об ошибках.

## B12: финальная проверка, Swagger/OpenAPI и оптимизация

### Swagger UI и OpenAPI

При запущенном приложении откройте:

- **Swagger UI:** [http://localhost:8080/swagger/](http://localhost:8080/swagger/).
- **OpenAPI JSON:** [http://localhost:8080/swagger/openapi.json](http://localhost:8080/swagger/openapi.json).
- Исходная спецификация: [cmd/server/docs/openapi.json](cmd/server/docs/openapi.json).

Спецификация OpenAPI `3.0.3` описывает 22 операции в 13 URL-путях части B:
CRUD пользователей, баланс, пополнения, проводки, товары, пополнение склада,
заказы, оплату и финансовый аудит. Указаны JSON-схемы запросов и ответов,
обязательные поля, `null`, параметры, ограничения денег и количества,
идемпотентность, ошибки и HTTP-статусы. Для `PATCH` описаны частичные изменения;
баланс и складской остаток через обычное редактирование не меняются.
SQL-отчёты и процедуры используются как SQL-объекты и не выдаются за новые
HTTP-маршруты. Маршруты разработчика A в эту спецификацию не добавляются.

Вкладка операции → **Try it out** → **Execute** отправляет настоящий запрос
к этому же серверу. Сначала создайте демонстрационного пользователя и товары,
затем подставляйте полученные ID в следующие операции. Для пополнения нужен
`Idempotency-Key`: одинаковый запрос с тем же ключом возвращает первоначальный
результат; для нового пополнения задавайте новый ключ.

Для просмотра `/api/audit` задайте серверу `AUDIT_READ_TOKEN`, нажмите
**Authorize** и вставьте только значение токена, без префикса `Bearer`.
Авторизация в спецификации требуется только этому маршруту. Без настройки
токена он возвращает `404`, с отсутствующим или неверным токеном — `401`.
Swagger UI не сохраняет токен после перезагрузки страницы.

Swagger UI `5.34.1`, CSS, JavaScript и спецификация встроены в Go-бинарник
через `go:embed`. Они доступны без CDN и интернета, в том числе при запуске
бинарника из другой папки. Лицензии и источник версии находятся в
[cmd/server/docs/swagger-ui](cmd/server/docs/swagger-ui/SOURCE.md).
Внешняя проверка спецификации из браузера отключена, сервер применяет
Content Security Policy и `nosniff`.

### Совместные проверки B02–B11

Обычные тесты и статическая проверка:

```powershell
go test ./...
go vet ./...
```

Полная проверка на отдельной PostgreSQL:

```powershell
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./... -count=1
go vet -tags integration ./...
```

Здесь нужна тестовая PostgreSQL и роль с `CREATEDB`, а также правом установить
доверенное расширение `btree_gist`. Каждый интеграционный тест создаёт свою
случайно названную базу, устанавливает схему и обновления, затем удаляет только
эту базу. В базу, указанную в `TEST_POSTGRES_URL`, схема не загружается.
Без переменной PostgreSQL-тесты пропускаются: обычный `go test ./...` сам по
себе не означает, что PostgreSQL был проверен.

Совместный HTTP-сценарий в
[financial_api_integration_test.go](cmd/server/financial_api_integration_test.go)
использует настоящие обработчики, DI, репозитории и PostgreSQL: CRUD
пользователя → пополнение и повтор → товары и склад → заказ с несколькими
позициями → оплата → история проводок и защищённый аудит. Проверяются
сохранённые цены, конкурентные оплаты, повторная оплата, нехватка денег и товара,
коды ошибок и запрет изменения связанной истории.

Дополнительные unit-тесты пользователей и пополнения проверяют bcrypt,
отсутствие паролей/хешей в аудите, частичные изменения, точность копеек,
лимит баланса, конфликт ключа и откат при ошибках хранилища. Существующие
интеграционные тесты охватывают B09-отчёты, VIEW/MATERIALIZED VIEW,
SQL-триггеры, обязательный аудит, возвраты и откат связанных изменений.
Тесты документации сопоставляют OpenAPI с зарегистрированными маршрутами
и публичными DTO, проверяют ссылки схем и доступность локальных ресурсов UI.

При установленном Edge или Chrome можно отдельно проверить отрисовку
Swagger UI в браузере без выполнения финансовых запросов:

```powershell
$env:B12_BROWSER_EXECUTABLE = 'C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe'
go test ./cmd/server -run TestSwaggerBrowserSmoke -count=1
Remove-Item Env:B12_BROWSER_EXECUTABLE
```

Путь замените на установленный браузер. Проверка запускает headless-браузер
с отдельным временным профилем и проверяет 22 операции и кнопку Try it out.
Без `B12_BROWSER_EXECUTABLE` только этот дополнительный тест пропускается.

Финальный прогон 16 ноября 2026 года: `go test ./... -count=1`,
`go test -tags integration ./... -count=1`, `go vet ./...` и
`go vet -tags integration ./...` прошли успешно. PostgreSQL-тесты выполнялись
в отдельной PostgreSQL 18.6; браузерная проверка также была включена.
Сборка приложения через `go build` завершилась успешно. Спецификация прошла
внешнюю валидацию OpenAPI 3.0; headless-проверка в установленном Microsoft Edge
подтвердила отрисовку всех 22 операций и доступность Try it out с действующей
политикой Content Security Policy и локальными ресурсами.

### Оптимизация и порядок SQL-скриптов

Индексы `users`, `payments`, `balance_transactions`, `products`,
`food_orders`, `order_items` и `audit_log` проверены на отдельной выборке
через `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)`.
Добавлен один частичный индекс в `b12_performance.sql`:

```sql
CREATE INDEX IF NOT EXISTS idx_audit_financial_changed
ON public.audit_log (changed_at DESC, audit_id DESC)
WHERE entity_name IN ('payments', 'balance_transactions');
```

Он ускоряет сортировку и получение страницы `GET /api/audit` с финансовыми
сущностями. На выборке из 61 801 записи аудита медиана общей страницы
уменьшилась с `12.357` до `1.516` мс: вместо полного чтения и сортировки
используется `Index Scan`. Это около 8 раз на данной тестовой выборке;
распределение данных, кэш и компьютер влияют на результат. Результаты страниц
до и после индекса совпадают. Для остальных проверенных запросов
дополнительные индексы не обоснованы.

Методика, список существующих индексов и измерения:
[docs/postgresql-performance.md](docs/postgresql-performance.md).
Фактические JSON-планы и времена:
[docs/explain-analysis.json](docs/explain-analysis.json).
Повторить измерения можно так:

```powershell
go test -tags integration ./internal/service -run TestB12FinancialAuditIndex -v -count=1
psql -h localhost -U postgres -v ON_ERROR_STOP=1 -d pcclub_test -f SQL_Scripts/explain_queries.sql
```

Второй запрос предназначен для заранее подготовленной тестовой базы;
замените примерные ID и ключ платежа в скрипте на существующие значения.
Скрипт диагностики выполняет только SELECT в транзакции для чтения.

Драйверы `install.sql` и `upgrade.sql` проверены через `psql`, запущенный
из другой папки: новая установка, однократная загрузка `demo_data.sql`
и два повторных обновления. Повторное обновление сохранило строки
пользователей, платежей, проводок, товаров, заказов и аудита. На демонстрационных
данных отчёты дали выручку `490`: сессии `390`, товары `100`; пополнение
внутреннего баланса в эту сумму не включено.

В финальной проверке исправлены два обнаруженных дефекта: удаление
пользователя со связями при SQLSTATE `23001` теперь возвращает `409`,
а исчерпание попыток подключения к PostgreSQL завершается ошибкой,
не парой `(nil, nil)`. Ожидание готовности БД учитывает отмену контекста.

### Условия демонстрации

Запускайте демонстрацию на localhost или в доверенной сети с тестовыми
данными. Остальные маршруты части B пока не имеют пользовательской
авторизации; отдельный токен защищает только чтение финансового аудита.
Для реального доступа по сети нужны общая авторизация и защищённый канал.

Существующие ограничения сохранены: заказ с нулевой общей стоимостью
не оплачивается по правилам текущей схемы; возвраты выполняются имеющимися
SQL-действиями, отдельный HTTP API возврата не добавлен. Это не мешает
демонстрации обычной оплаты наличными, картой и с баланса. Код маршрутов
и бизнес-процессов разработчика A не расширялся.

## Примеры запросов

```bash
# Регистрация
curl -X POST http://localhost:8080/api/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"flow.demo","email":"flow.demo@example.test","password":"secret"}'

# Запуск сессии (оплата наличными, 1 час)
curl -X POST http://localhost:8080/api/sessions \
  -H 'Content-Type: application/json' \
  -d '{"user_id":1,"place_id":2,"tariff_id":2,"duration_minutes":60,"discount_code":"VIP20","payment_method":"cash"}'
```

Способы оплаты: `cash`, `card`, `balance` (списание с баланса через
проводку в `balance_transactions`), а также автоматический `free` при
нулевой сумме (например, 100% скидка).

Старт сессии выполняется в одной транзакции: INSERT сессии + INSERT
платежа (+ проводка для `balance`), поскольку схема требует через
deferred-триггеры, что активная сессия имеет успешный платёж.

