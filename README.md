# pc-club — рефакторинг на Repository Pattern

## Структура проекта

```
course_proj/
├── cmd/server/main.go        # точка входа, HTTP-сервер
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
│       ├── user_usecase.go           # бизнес-логика пользователей (CreateUser с bcrypt)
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
- **Аудит**: сервисный слой пишет записи в `audit_log` для `users` (регистрация) и `sessions` (старт/завершение) в той же транзакции, что и основное действие; `tariffs`/`reservations`/`products`/`discounts` аудируются триггерами БД (`write_audit_log`). Пароль-хеш в аудит-JSON не попадает.

## Запуск

1. Поднять PostgreSQL и выполнить схему:
   ```bash
   createdb pcclub
   psql -d pcclub -f SQL_Scripts/create_comp_club.sql
   ```
2. Настроить окружение (`.env` или env-переменные):
   ```
   POSTGRES_URL="postgres://user:pass@localhost:5432/pcclub?sslmode=disable"
   BCRYPT_COST=10
   SERVER_ADDR=:8080
   ```
3. Собрать и запустить:
   ```bash
   go build -o bin/server ./cmd/server
   ./bin/server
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

## Тесты

Интеграционные тесты удалены; для ручной проверки используйте curl-примеры
выше и `demo_data.sql`.

## Зависимости

- `github.com/jackc/pgx/v5` — драйвер PostgreSQL
- `golang.org/x/crypto/bcrypt` — хеширование паролей
