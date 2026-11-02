# pc-club — рефакторинг на Repository Pattern

## Структура проекта

```
pc-club/
├── cmd/server/
│   ├── main.go              # точка входа, HTTP-сервер
│   └── user_handlers.go     # HTTP-маршруты CRUD пользователей и пополнения
├── internal/
│   ├── config/config.go      # конфигурация (POSTGRES_URL, BCRYPT_COST, SERVER_ADDR)
│   ├── database/
│   │   ├── db.go             # интерфейс DB (пул/транзакция)
│   │   └── pool.go           # создание pgxpool + ожидание готовности БД
│   ├── di/container.go       # DI-контейнер, сборка зависимостей
│   ├── model/entities.go     # модели БД (14 структур)
│   ├── repository/
│   │   ├── user_repository.go        # UserRepository
│   │   ├── audit_repository.go       # AuditRepository (audit_log)
│   │   ├── zone_repository.go        # ZoneRepository (zones/places/devices)
│   │   ├── tariff_repository.go      # TariffRepository (tariffs/discounts)
│   │   ├── session_repository.go     # SessionRepository (sessions/reservations)
│   │   └── money_repository.go       # MoneyRepository (payments/balance_transactions/products)
│   └── service/
│       ├── user_usecase.go           # CRUD пользователей, bcrypt, аудит, чтение баланса
│       ├── balance_usecase.go        # пополнение баланса, защита от повторного платежа
│       └── session_usecase.go        # бизнес-логика сессий
├── SQL_Scripts/
│   ├── create_comp_club.sql  # миграция схемы PostgreSQL (14 таблиц + MV)
│   └── demo_data.sql         # семенные данные
└── theory/
    └── computer_club_schema.pdf  # ER-модель
```

## Принципы архитектуры

- **Repository Pattern**: `internal/repository/*` — только CRUD над БД, интерфейсы (`UserRepository` и т.д.).
- **Service/UseCase Layer**: `internal/service/*` — бизнес-логика (валидация, bcrypt, расчёт скидок), зависит от репозиториев, а не от pgx напрямую.
- **DI Container**: `internal/di/container.go` — единственный источник создания компонентов; зависимости передаются конструктором.
- **DB abstraction**: `internal/database.DB` — интерфейс, покрывающий `Query`/`QueryRow`/`Exec`/`Begin`, чтобы можно было подменить БД в тестах.
- **Transакции**: вызывающий код получает `database.DB` и может вызвать `Begin()` — слой репозиториев нейтрален к транзакциям.
- **Аудит**: сервисный слой пишет записи в `audit_log` для `users` (создание, изменение, удаление), `payments` (пополнение баланса) и `sessions` (старт/завершение) в той же транзакции, что и основное действие; `tariffs`/`reservations`/`products`/`discounts` аудируются триггерами БД (`write_audit_log`). Пароль и его хеш в аудит-JSON не попадают.

## Запуск

1. Поднять PostgreSQL и выполнить схему:
   ```bash
   createdb pcclub
   psql -d pcclub -f SQL_Scripts/create_comp_club.sql
   ```
2. Настроить переменные окружения. Пример для PowerShell:
   ```powershell
   $env:POSTGRES_URL = 'postgres://user:pass@localhost:5432/pcclub?sslmode=disable'
   $env:BCRYPT_COST = '10'
   $env:SERVER_ADDR = ':8080'
   ```
   Файл `.env` автоматически не загружается. Подставьте свои данные PostgreSQL.
3. Собрать и запустить:
   ```bash
   go build -o bin/server ./cmd/server
   ./bin/server
   ```

Из корня проекта также можно запустить `go run ./cmd/server`. Нужна версия
Go, указанная в `go.mod`.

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
в одной транзакции. Баланс обновляет существующий триггер PostgreSQL при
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

