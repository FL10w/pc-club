# pc-club — рефакторинг на Repository Pattern

## Структура проекта

```
pc-club/
├── cmd/server/
│   ├── main.go              # точка входа, HTTP-сервер
│   ├── zone_handlers.go     # A02: HTTP-маршруты CRUD зон
│   ├── place_handlers.go    # A03: CRUD компьютерных мест и фильтры
│   ├── device_handlers.go   # A04: CRUD оборудования и безопасное перемещение
│   ├── tariff_handlers.go   # A05: CRUD тарифов и фильтры
│   ├── discount_handlers.go # A05: CRUD скидок и nullable PATCH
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
│       ├── zone_usecase.go           # A02: CRUD зон, валидация, блокировка при PATCH
│       ├── place_usecase.go          # A03: CRUD мест, ограничения сессий и бронирований
│       ├── device_usecase.go         # A04: оборудование, NULL-поля, состояния и перемещение
│       ├── tariff_usecase.go         # A05: тарифы и защита истории сессий
│       ├── discount_usecase.go       # A05: условия скидок, даты и точные суммы
│       ├── user_usecase.go           # CRUD пользователей, bcrypt, аудит, чтение баланса
│       ├── balance_usecase.go        # пополнение баланса, защита от повтора, история операций
│       ├── product_usecase.go        # CRUD товаров и управление остатками
│       ├── order_usecase.go          # создание, состав, просмотр и отмена неоплаченных заказов
│       ├── session_usecase.go        # бизнес-логика сессий
│       └── audit_usecase.go          # проверка фильтра и пагинации финансового аудита
├── SQL_Scripts/
│   ├── install.sql          # установка схемы и обновлений в новую пустую БД
│   ├── upgrade.sql          # повторяемое обновление существующей схемы
│   ├── create_comp_club.sql  # схема PostgreSQL, VIEW и MATERIALIZED VIEW
│   ├── demo_data.sql         # семенные данные
│   ├── reports.sql           # пять аналитических отчётов B09
│   ├── b09_update_revenue_view.sql # обновление аналитического MV существующей БД
│   ├── b10_routines.sql      # сверка баланса, корректировка и финансовая статистика
│   ├── b10_integrity.sql     # усиление финансовых триггеров
│   ├── b11_financial_audit.sql # финансовый аудит и защита журнала
│   ├── b12_performance.sql  # обоснованный индекс финансового аудита
│   ├── a05_pricing_locks.sql # блокировки тарифов/скидок при создании сессий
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

## A02: CRUD зон компьютерного клуба

Модуль управляет зонами: общий зал, VIP-зал, турнирная зона. Используется
существующая таблица `zones`; её схема и внешние ключи не изменяются.
Реализация A02 не добавляет управление местами, устройствами или тарифами.

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/zones` | Создание, `201`, объект зоны и `Location: /api/zones/{id}` |
| `GET` | `/api/zones?limit=50&offset=0` | Список, `200`, сортировка `zone_id ASC` |
| `GET` | `/api/zones/{id}` | Одна зона, `200` |
| `PATCH` | `/api/zones/{id}` | Частичное изменение, `200`, обновлённый объект |
| `DELETE` | `/api/zones/{id}` | Удаление свободной зоны, `204`, без тела |

Название обязательно: после удаления пробелов по краям от 1 до 80 символов.
Длина считается в символах Unicode, а не байтах. Названия уникальны согласно
существующему `UNIQUE(name)` PostgreSQL, с учётом регистра. Описание необязательно;
при создании пропущенное описание и `null` сохраняются как SQL `NULL`.
Без `is_active` новая зона активна (`true`). Для списка `limit` от 1 до 100,
по умолчанию 50; `offset` от 0, по умолчанию 0. Пустая страница — `[]`.

Пример тела `POST /api/zones`:

```json
{
  "name": "VIP-зал",
  "description": "Компьютеры повышенной производительности",
  "is_active": true
}
```

Пример ответа `201`:

```json
{
  "zone_id": 7,
  "name": "VIP-зал",
  "description": "Компьютеры повышенной производительности",
  "is_active": true,
  "created_at": "2026-11-16T12:00:00Z",
  "updated_at": "2026-11-16T12:00:00Z"
}
```

В PATCH отсутствие поля оставляет прежнее значение. `{"description":null}`
очищает описание, `{"description":"Новое описание"}` заменяет его,
`{"is_active":false}` отключает зону. Значения `null` для `name` и `is_active`
не разрешены. Пустое изменение `{}`, неизвестные поля, неправильные типы,
несколько JSON-значений подряд и тело больше 1 МиБ отклоняются.

Удаление и отключение — разные операции. Внешние ключи на `zones` защищают
связанные места, тарифы, скидки и другие существующие связи. Используемую зону
удалить нельзя: сервер возвращает `409`, связанные строки не удаляются.
Такую зону можно сохранить и отключить через `PATCH` с `is_active=false`.
Отдельные проверки «есть ли связи» перед удалением не заменяют ограничения
PostgreSQL: именно внешний ключ защищает и при конкурентном создании связи.

Ошибки имеют общий JSON-формат `{"error":"описание"}`:

| Статус | Причина |
|---|---|
| `400` | Некорректный ID, JSON, пагинация или пустой PATCH |
| `404` | Зона не найдена |
| `405` | Метод не поддерживается; заголовок `Allow` содержит допустимые методы |
| `409` | Повторное название или удаление зоны со связями |
| `422` | Недопустимое название или описание |
| `500` | Внутренняя ошибка; SQL и подробности подключения не раскрываются |

Проверка через PowerShell после обычного запуска сервера:

```powershell
$base = 'http://localhost:8080'
$body = @{ name = ' VIP-зал '; description = 'Быстрые компьютеры' } | ConvertTo-Json
$zone = Invoke-RestMethod -Method Post -Uri "$base/api/zones" `
    -ContentType 'application/json; charset=utf-8' -Body $body
$zoneId = $zone.zone_id
Invoke-RestMethod -Uri "$base/api/zones?limit=10&offset=0"
Invoke-RestMethod -Uri "$base/api/zones/$zoneId"
Invoke-RestMethod -Method Patch -Uri "$base/api/zones/$zoneId" `
    -ContentType 'application/json' -Body '{"description":null,"is_active":false}'
# Успех только если к этой зоне не привязаны места, тарифы или скидки.
Invoke-RestMethod -Method Delete -Uri "$base/api/zones/$zoneId"
```

Все пять операций находятся в группе **Zones** общего Swagger UI:
`http://localhost:8080/swagger/`. Разверните операцию → **Try it out** →
**Execute**. POST, PATCH и DELETE действительно изменяют демонстрационную БД.
Спецификация: `http://localhost:8080/swagger/openapi.json`.
Авторизация A02 не добавляется; для демонстрации используйте localhost
или доверенную среду с тестовыми данными.

Путь запроса: `cmd/server/zone_handlers.go` проверяет HTTP и JSON →
`internal/service/zone_usecase.go` проверяет бизнес-правила →
`internal/repository/zone_repository.go` выполняет параметризованный SQL →
PostgreSQL возвращает результат → handler преобразует его в JSON.
`internal/di/container.go` создаёт `ZoneUseCase` с существующим `ZoneRepository`
и общим пулом БД; `newServerMux()` в `cmd/server/main.go` подключает маршруты.
PATCH читает строку с блокировкой `FOR UPDATE` и сохраняет изменения
в одной транзакции, чтобы параллельные частичные изменения не теряли поля.
Время `updated_at` обновляет уже существующий SQL-триггер.
Прежние методы работы с зонами, местами и устройствами сохраняются.

Unit- и HTTP-тесты находятся в `zone_usecase_test.go` и `zone_handlers_test.go`;
проверки с настоящей PostgreSQL — в `zone_integration_test.go`.
`cmd/server/zone_api_integration_test.go` проверяет CRUD через настоящий
HTTP-сервер, DI, сервис и PostgreSQL, включая NULL, откат изменения с повторным
названием и конфликт удаления связанной зоны.
Команды из корня проекта:

```powershell
go test ./...
go vet ./...
go build ./cmd/server
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./... -count=1
```

Для интеграционных тестов нужна отдельная тестовая PostgreSQL с `CREATEDB`
и возможностью установить `btree_gist`. Каждый тест создаёт случайно названную
базу и удаляет только её; схема не загружается в переданную административную
базу. Без `TEST_POSTGRES_URL` PostgreSQL-тесты пропускаются.

Спецификация A02 прошла внешнюю проверку OpenAPI 3.0.3. Тесты документации
сопоставили все маршруты и поля ответа с Go-кодом; headless-проверка
Microsoft Edge отобразила все 27 операций общей спецификации, включая зоны,
и кнопку Try it out. При проверке A02 прошли `go test ./... -count=1`,
`go vet ./...`, `go vet -tags integration ./...`, сборка
`go build -o bin/pcclub.exe ./cmd/server` и полный
`go test -tags integration ./... -count=1` на отдельной PostgreSQL 18.6.
Общий прогон включал существующие тесты сессий и B02–B12.

## A03: CRUD компьютерных мест

Место — физическая позиция в зоне клуба; компьютер устанавливается отдельно.
Для создания места оборудование не требуется. Используются существующие
таблица `places`, модель `model.Place` и `ZoneRepository`, без изменения схемы БД.

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/places` | Создание, `201`, объект места и `Location: /api/places/{id}` |
| `GET` | `/api/places?limit=50&offset=0` | Список, `200`, сортировка `place_id ASC` |
| `GET` | `/api/places/{id}` | Одно место, `200` |
| `PATCH` | `/api/places/{id}` | Частичное изменение, `200`, обновлённый объект |
| `DELETE` | `/api/places/{id}` | Физическое удаление свободного от связей места, `204` без тела |

Обязательные поля POST: `zone_id` существующей зоны и `place_number` от 1
до 2147483647. Номер уникален внутри зоны; в другой зоне он может повторяться.
Поле `status` необязательно: при отсутствии используется `active`. Допустимые значения:

| Статус | Назначение |
|---|---|
| `active` | Место работает; это не означает, что оно свободно сейчас |
| `maintenance` | Место на обслуживании |
| `retired` | Место выведено из эксплуатации |

Пример создания:

```http
POST /api/places
Content-Type: application/json

{"zone_id":1,"place_number":5,"status":"active"}
```

Пример ответа (ID и даты условные):

```json
{
  "place_id": 12,
  "zone_id": 1,
  "place_number": 5,
  "status": "active",
  "created_at": "2026-11-16T12:00:00Z",
  "updated_at": "2026-11-16T12:00:00Z"
}
```

GET списка принимает необязательные `zone_id` и `status`, например
`/api/places?zone_id=1&status=active&limit=10&offset=0`.
`limit`: по умолчанию 50, диапазон 1–100; `offset`: по умолчанию 0,
неотрицательный. Фильтры указываются не более одного раза, зона — положительный
BIGINT, статус — одно из трёх точных значений выше. Некорректные фильтры дают
`400`. Нет подходящих записей, включая отсутствующую зону в фильтре: `200` и `[]`.
Поиск свободных мест на заданное время сюда не входит.

PATCH разрешает `zone_id`, `place_number`, `status`. Отсутствующие поля
сохраняются; `{}`, неизвестные поля, `null`, неверные JSON-типы, несколько
JSON-значений подряд и тело больше 1 МиБ отклоняются с `400`.
Пример: `{"status":"maintenance"}`. Правила изменения:

- Нельзя переводить место в `maintenance` или `retired`, пока идёт активная сессия.
- Ожидающее (`pending`) или подтверждённое (`confirmed`) бронирование с ещё
  не наступившим `ends_at` также запрещает такое изменение; учитываются
  будущие и уже начавшиеся бронирования. Истёкшее или отменённое бронирование
  само по себе не запрещает отключение.
- Перенос в другую зону запрещён при любой истории сессий или бронирований,
  в том числе завершённых и отменённых. Ссылки на старые тарифы и историю сохраняются.
- Новая зона должна существовать; пара `(zone_id, place_number)` остаётся уникальной.

Проверки и UPDATE выполняются в одной транзакции с блокировкой строки места
`FOR UPDATE`. Существующие SQL-триггеры создания сессий и бронирований
блокируют ту же строку: параллельный запрос сначала дожидается предыдущего,
затем проверяет актуальное состояние. `updated_at` меняет существующий триггер.
Отдельные миграции для A03 не нужны.

DELETE запрещён, если есть связанные `devices`, `reservations` или `sessions`,
независимо от их статуса. Внешние ключи PostgreSQL остаются окончательной
защитой и возвращаются клиенту как `409`; каскадного удаления нет.
`status=retired` сохраняет место и его историю, а не удаляет их.

| HTTP | Причина |
|---|---|
| `400` | ID, JSON, неизвестные/null-поля, отсутствие обязательных полей, пустой PATCH, фильтры или пагинация |
| `404` | Место или целевая зона не найдены |
| `405` | Метод не поддерживается; заголовок `Allow` перечисляет допустимые |
| `409` | Повтор номера в зоне, связи при удалении, активная сессия/бронь, перенос места с историей или конфликт транзакций |
| `422` | Недопустимый номер, zone_id или статус корректного JSON-типа |
| `500` | Внутренняя ошибка; SQL и параметры подключения не раскрываются |

Файлы и функции модуля:

- `cmd/server/place_handlers.go`: `registerPlaceRoutes`, обработчики CRUD,
  `create`, `list`, `get`, `update`, `delete`; `publicPlace` формирует DTO,
  `placeIDFromRequest` и `placeFilterFromRequest` разбирают параметры,
  `writePlaceServiceError` преобразует сервисные ошибки в HTTP.
- `internal/service/place_usecase.go`: `NewPlaceUseCase` создаёт сервис;
  `CreatePlace`, `GetPlace`, `ListPlaces`, `UpdatePlace`, `DeletePlace`
  выполняют CRUD с согласованной проверкой связей. `validatePlace` и
  `validPlaceStatus` проверяют значения, `placeError` преобразует ошибки БД.
- `internal/repository/zone_repository.go`: прежние `CreatePlace`, `GetPlaceByID`
  и новые `ListPlaces`, `GetPlaceByIDForUpdate`, `GetPlaceUsage`, `UpdatePlace`,
  `DeletePlace`; только параметризованные SQL-запросы. `scanPlace` считывает
  одну строку в существующую модель `model.Place`.
- `internal/di/container.go` создаёт `PlaceUseCase` из существующего репозитория
  и общего пула. `newServerMux()` в `cmd/server/main.go` подключает пять маршрутов.

Путь запроса: HTTP → `place_handlers.go` (JSON и параметры) →
`place_usecase.go` (правила и транзакция) → `zone_repository.go` (SQL) →
PostgreSQL → модель → публичный DTO → JSON и HTTP-статус.

Демонстрация преподавателю после обычного запуска приложения:

1. Откройте `http://localhost:8080/swagger/`, создайте зону в **Zones** и запомните `zone_id`.
2. В **Places → createPlace → Try it out** создайте место с этим `zone_id`
   и `place_number: 5`; `status` можно опустить. Ответ `201`, статус `active`.
3. Повторите создание той же пары: `409`. В другой зоне номер 5 разрешён.
4. Проверьте **getPlace** и **listPlaces** с `zone_id`, `status`, `limit`, `offset`.
5. В **updatePlace** отправьте `{"status":"maintenance"}` и проверьте сохранение номера.
6. Удалите место без связей через **deletePlace**: `204`; повторный GET вернёт `404`.
   На существующем месте с оборудованием или историей DELETE даст `409`.

Пример проверки через PowerShell:

```powershell
$base = 'http://localhost:8080'
$body = @{ zone_id = 1; place_number = 5 } | ConvertTo-Json
$place = Invoke-RestMethod -Method Post -Uri "$base/api/places" `
    -ContentType 'application/json' -Body $body
$placeId = $place.place_id
Invoke-RestMethod -Uri "$base/api/places/$placeId"
Invoke-RestMethod -Uri "$base/api/places?zone_id=1&status=active&limit=10&offset=0"
Invoke-RestMethod -Method Patch -Uri "$base/api/places/$placeId" `
    -ContentType 'application/json' -Body '{"status":"maintenance"}'
Invoke-RestMethod -Method Delete -Uri "$base/api/places/$placeId"
```

Тесты: `internal/service/place_usecase_test.go`, `cmd/server/place_handlers_test.go`,
`internal/service/place_integration_test.go` и `cmd/server/place_api_integration_test.go`.
Интеграционные тесты используют случайно названную отдельную БД, не изменяя
базу из `TEST_POSTGRES_URL`; без этой переменной они пропускаются.

```powershell
go test ./...
go vet ./...
go build -o bin/pcclub.exe ./cmd/server
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./... -count=1
go vet -tags integration ./...
```

Для PostgreSQL-тестов нужна отдельная тестовая PostgreSQL, роль с `CREATEDB`
и возможность установить `btree_gist`. Полный прогон проверяет также A02,
игровые сессии и готовые финансовые модули B02–B12.
Спецификация A03 прошла внешний валидатор OpenAPI 3.0.3 и тесты соответствия
маршрутам/DTO; headless-проверка Microsoft Edge отобразила все 32 операции,
группу Places и кнопку Try it out. Проверка не отправляет CRUD-запросы.
При проверке A03 прошли `go test ./... -count=1`, `go vet ./...`,
`go vet -tags integration ./...`, сборка `go build -o bin/pcclub.exe ./cmd/server`
и полный `go test -tags integration ./... -count=1` на отдельной PostgreSQL 18.6.
Проверены также четыре конкурентных сценария с настоящими блокировками:
обе очередности PATCH относительно начала сессии и создания бронирования.
Тесты подтверждают ожидание через `pg_stat_activity`, сохранение корректного
статуса места и откат отклонённой операции.
Обработка оборудования, API бронирований и поиск свободных мест остаются
за пределами A03; авторизация использует общие текущие правила проекта.

## A04: CRUD оборудования компьютерного клуба

Место (`places`) — позиция в зоне, компьютер (`devices`) — физическое
оборудование на этой позиции. На месте может находиться не более одного
компьютера. Регистрация оборудования разрешена также на неактивном месте
или в неактивной зоне: пригодность для игровой сессии проверяется отдельно.
Используются существующая таблица `devices`, модель `model.Device` и
`ZoneRepository`. Структура таблиц не меняется.

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/devices` | Создание, `201`, объект компьютера и `Location: /api/devices/{id}` |
| `GET` | `/api/devices?limit=50&offset=0` | Список, `200`, сортировка `device_id ASC` |
| `GET` | `/api/devices/{id}` | Один компьютер, `200` |
| `PATCH` | `/api/devices/{id}` | Частичное изменение характеристик, статуса или места, `200` |
| `DELETE` | `/api/devices/{id}` | Безопасное физическое удаление, `204` без тела |

Обязательные поля POST: положительный `place_id`, непустые `cpu`, `gpu`
и `ram_gb` от 1 до 32767. CPU/GPU обрезаются по краям и должны содержать
от 1 до 120 Unicode-символов. Строки должны быть корректным UTF-8 без NUL.
`storage_gb` — от 1 до 2147483647 либо NULL. `inventory_code` необязателен,
уникален при наличии, максимум 60 символов; `operating_system` — максимум
100 символов. Необязательные строки сохраняются точно, включая пустую строку;
пустая строка отличается от NULL. Несколько компьютеров могут не иметь
инвентарного номера, но одинаковый непустой или пустой номер уникален по БД.

| Статус компьютера | Значение |
|---|---|
| `working` | Исправен; используется по умолчанию, если статус не передан |
| `maintenance` | На обслуживании |
| `retired` | Выведен из эксплуатации, но остаётся в инвентарном учёте |

Статус оборудования не равен статусу места и не показывает занятость.
Компьютер `working` может быть занят сессией. Явно переданный пустой или
неизвестный статус отклоняется; изменение CPU/GPU/RAM не меняет статус.

Пример создания (место 5 должно существовать):

```http
POST /api/devices
Content-Type: application/json

{
  "place_id": 5,
  "inventory_code": "PC-005",
  "cpu": "Intel Core i7-14700K",
  "gpu": "NVIDIA RTX 4070",
  "ram_gb": 32,
  "storage_gb": 1000,
  "operating_system": "Windows 11"
}
```

Ответ `201` (ID и даты условные):

```json
{
  "device_id": 10,
  "place_id": 5,
  "inventory_code": "PC-005",
  "cpu": "Intel Core i7-14700K",
  "gpu": "NVIDIA RTX 4070",
  "ram_gb": 32,
  "storage_gb": 1000,
  "operating_system": "Windows 11",
  "status": "working",
  "created_at": "2026-11-16T12:00:00Z",
  "updated_at": "2026-11-16T12:00:00Z"
}
```

GET списка принимает `place_id`, `status`, `limit`, `offset`, например
`/api/devices?place_id=5&status=working&limit=10&offset=0`.
Фильтр места — положительный BIGINT, статус — точное значение из таблицы.
`limit` по умолчанию 50, диапазон 1–100; `offset` по умолчанию 0,
неотрицательный. Каждый параметр передаётся не более одного раза.
Некорректные фильтры дают `400`. Пустая страница и фильтр по отсутствующему
месту возвращают `200` и `[]`. Поиск доступности по времени относится к A06.

PATCH разрешает восемь полей: `place_id`, `inventory_code`, `cpu`, `gpu`,
`ram_gb`, `storage_gb`, `operating_system`, `status`. Отсутствующее поле
сохраняется; для трёх необязательных полей NULL очищает значение:

```json
{"inventory_code":null,"storage_gb":null,"operating_system":null}
```

Примеры других изменений: `{"gpu":"NVIDIA RTX 4080","ram_gb":64}`,
`{"status":"maintenance"}`, `{"place_id":6}`. NULL для обязательных полей,
неизвестные поля, `{}`, неверные JSON-типы, несколько JSON-значений подряд
и тело больше 1 МиБ отклоняются с `400`. Дату `updated_at` меняет уже
существующий SQL-триггер.

Правила состояния, перемещения и удаления:

- Перевод `working` в `maintenance`/`retired` запрещён, если на исходном месте
  есть активная сессия либо `pending`/`confirmed` бронирование с ещё не
  наступившим `ends_at`. Учитываются будущие и уже начавшиеся бронирования.
- Перемещение запрещено при таких же операциях на исходном месте. Целевое
  место должно существовать и не содержать другого компьютера.
- DELETE проверяет отсутствие активной сессии и незавершённых блокирующих
  бронирований. Завершённые сессии сами по себе не запрещают обслуживание,
  перемещение или удаление компьютера.
- Исторические `place_id` в сессиях и бронированиях не переписываются.
  DELETE не удаляет место, сессии, бронирования, платежи и проводки.
  Для сохранения самого компьютера в инвентарном учёте используется `retired`.

Создание, изменение и удаление выполняются в транзакции. Сначала блокируются
строки исходного и целевого места в порядке возрастания ID, затем строка
компьютера. После блокировок установка проверяется повторно: если другой
запрос успел переместить компьютер, возвращается `409`. Проверки игровых
операций и запись выполняются под теми же блокировками. Существующие
SQL-триггеры сессий и бронирований блокируют строку места до проверки рабочего
компьютера; это согласует A04 с конкурентным стартом игровых операций.
Ограничения UNIQUE и FK остаются окончательной защитой.

| HTTP | Причина |
|---|---|
| `400` | ID, JSON, обязательное поле отсутствует, запрещённый NULL, пустой PATCH, фильтр или пагинация |
| `404` | Компьютер или целевое место не найдены |
| `405` | Метод не поддерживается; допустимые методы перечислены в `Allow` |
| `409` | Место занято другим компьютером, повтор инвентарного номера, активная сессия/бронь, конфликт транзакций или связей |
| `422` | Недопустимая характеристика, статус, place_id или объём памяти корректного JSON-типа |
| `500` | Внутренняя ошибка без SQL и параметров подключения в ответе |

Файлы и назначение функций:

- `cmd/server/device_handlers.go`: пять HTTP-обработчиков, `registerDeviceRoutes`,
  `publicDevice` для публичного DTO, `deviceIDFromRequest` и
  `deviceFilterFromRequest` для параметров, `decodeDeviceJSON` для nullable JSON,
  `writeDeviceServiceError` для безопасных HTTP-ошибок.
- `internal/service/device_usecase.go`: `NewDeviceUseCase`, `CreateDevice`,
  `GetDevice`, `ListDevices`, `UpdateDevice`, `DeleteDevice`; валидация,
  NULL-семантика, транзакции, блокировки и проверка игровых операций.
  `lockDevice` захватывает места и компьютер с повторной проверкой установки;
  `requireEmptyDevicePlace` и `requireIdleDevicePlace` проверяют целевое место
  и игровые операции. `hasDeviceChanges` и `applyDeviceUpdate` обрабатывают
  частичный ввод; `validateDevice`, `validDeviceText`, `validDeviceStatus`
  проверяют поля; `deviceError` преобразует ожидаемые ошибки PostgreSQL.
- `internal/repository/zone_repository.go`: прежние `CreateDevice`,
  `GetDeviceByPlace`; новые `GetDeviceByID`, `GetDeviceByIDForUpdate`,
  `ListDevices`, `UpdateDevice`, `DeleteDevice`, `scanDevice` для чтения строки
  в модель. Все данные запросов передаются параметрами SQL.
- `internal/di/container.go` подключает `DeviceUseCase` к существующему
  `ZoneRepository` и общему пулу. `cmd/server/main.go` регистрирует маршруты.
- `cmd/server/docs/openapi.json`, `docs/index.html`, `docs_handlers_test.go`,
  `docs_browser_test.go` описывают и проверяют общий Swagger UI.

Путь запроса: HTTP → `device_handlers.go` (формат и параметры) →
`device_usecase.go` (правила и транзакция) → `zone_repository.go` (SQL) →
PostgreSQL → `model.Device` → публичный DTO → JSON и HTTP-статус.

Демонстрация через `http://localhost:8080/swagger/`:

1. В **Zones** создайте зону, затем в **Places** два места этой зоны.
   Используйте фактически возвращённые ID.
2. В **Devices → createDevice → Try it out** создайте компьютер на первом
   месте; ожидаются `201`, `Location` и статус `working`.
3. Повторите создание на том же месте: `409`. Проверьте **getDevice** и
   **listDevices** с фильтрами и пагинацией.
4. Через **updateDevice** измените GPU/RAM, затем очистите необязательные
   поля через NULL. Остальные поля и статус должны сохраниться.
5. Переместите компьютер на второе пустое место через `{"place_id":...}`.
   Переведите в `maintenance` и обратно в `working`.
6. Через **deleteDevice** удалите компьютер без текущих игровых операций:
   `204`. Оба места сохраняются. На месте с активной сессией или действующей
   бронью отключение, перемещение и удаление вернут `409`.

Пример PowerShell с получением ID из ответов:

```powershell
$base = 'http://localhost:8080'
$suffix = [guid]::NewGuid().ToString('N')
$zoneBody = @{ name = "A04 demo $suffix" } | ConvertTo-Json
$zone = Invoke-RestMethod -Method Post -Uri "$base/api/zones" `
    -ContentType 'application/json' -Body $zoneBody
$places = @(1, 2 | ForEach-Object {
    $body = @{ zone_id = $zone.zone_id; place_number = $_ } | ConvertTo-Json
    Invoke-RestMethod -Method Post -Uri "$base/api/places" `
        -ContentType 'application/json' -Body $body
})
$body = @{
    place_id = $places[0].place_id; inventory_code = "PC-$suffix"
    cpu = 'Intel Core i7'; gpu = 'NVIDIA RTX 4070'; ram_gb = 32
    storage_gb = 1000; operating_system = 'Windows 11'
} | ConvertTo-Json
$device = Invoke-RestMethod -Method Post -Uri "$base/api/devices" `
    -ContentType 'application/json' -Body $body
$deviceId = $device.device_id
Invoke-RestMethod -Uri "$base/api/devices/$deviceId"
Invoke-RestMethod -Uri "$base/api/devices?status=working&limit=10&offset=0"
Invoke-RestMethod -Method Patch -Uri "$base/api/devices/$deviceId" `
    -ContentType 'application/json' -Body '{"gpu":"NVIDIA RTX 4080","ram_gb":64}'
Invoke-RestMethod -Method Patch -Uri "$base/api/devices/$deviceId" `
    -ContentType 'application/json' -Body '{"inventory_code":null,"storage_gb":null,"operating_system":null}'
$move = @{ place_id = $places[1].place_id } | ConvertTo-Json
Invoke-RestMethod -Method Patch -Uri "$base/api/devices/$deviceId" `
    -ContentType 'application/json' -Body $move
Invoke-RestMethod -Method Delete -Uri "$base/api/devices/$deviceId"
```

Тесты: `internal/service/device_usecase_test.go`,
`internal/service/device_integration_test.go`, `cmd/server/device_handlers_test.go`,
`cmd/server/device_api_integration_test.go`. Интеграционные тесты используют
случайно названные отдельные базы из существующей инфраструктуры проекта,
не загружая схему в базу из `TEST_POSTGRES_URL`.

```powershell
go test ./...
go vet ./...
go build -o bin/pcclub.exe ./cmd/server
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./... -count=1
go vet -tags integration ./...
```

Нужна отдельная тестовая PostgreSQL, роль с `CREATEDB` и возможностью установить
`btree_gist`. Без `TEST_POSTGRES_URL` интеграционные проверки пропускаются.
Спецификация A04 прошла внешний валидатор OpenAPI 3.0.3. Семь тестов
Swagger/OpenAPI прошли, включая headless-проверку Microsoft Edge: отображены
все 37 операций, группа Devices и кнопка Try it out. Проверка браузера
не отправляет CRUD-запросы. Предыдущие API и схемы спецификации сохранены.
При проверке A04 прошли `go test ./... -count=1`, `go vet ./...`,
`go vet -tags integration ./...`, сборка `go build -o bin/pcclub.exe ./cmd/server`
и полный `go test -tags integration ./... -count=1` на отдельной PostgreSQL 18.6.
Проверены конкурентные создание и частичные обновления, встречные перемещения,
обе очередности обслуживания/перемещения/удаления относительно старта сессии,
конкурентное бронирование и устаревшее чтение места установки. Тесты используют
настоящие блокировки и подтверждают ожидание через `pg_stat_activity`.
HTTP-сценарий отдельно подтверждает сохранность завершённой сессии, платежа
и компьютерных мест после удаления оборудования.
Авторизация использует общие текущие правила проекта. API бронирований и
поиск свободных компьютеров по времени остаются отдельными заданиями.

## A05: CRUD тарифов и скидок

Тариф задаёт цену и длительность сессии для одной зоны. Скидка задаёт правило
`percent` или `fixed` для зоны либо всего клуба (`zone_id = NULL`). Используются
существующие таблицы `tariffs`, `discounts`, модели и `TariffRepository`.

| Метод | Маршрут | Результат |
|---|---|---|
| `POST` | `/api/tariffs` | Создание, `201`, объект тарифа и `Location` |
| `GET` | `/api/tariffs` | Список, `200`, `tariff_id ASC` |
| `GET` | `/api/tariffs/{id}` | Тариф, `200` |
| `PATCH` | `/api/tariffs/{id}` | Частичное изменение, `200` |
| `DELETE` | `/api/tariffs/{id}` | Удаление неиспользованного тарифа, `204` |
| `POST` | `/api/discounts` | Создание, `201`, объект скидки и `Location` |
| `GET` | `/api/discounts` | Список, `200`, `discount_id ASC` |
| `GET` | `/api/discounts/{id}` | Скидка, `200` |
| `PATCH` | `/api/discounts/{id}` | Частичное изменение, `200` |
| `DELETE` | `/api/discounts/{id}` | Удаление неиспользованной скидки, `204` |

POST тарифа требует `zone_id`, `name`, `duration_minutes`, `price`.
Зона должна существовать; название после обрезки пробелов содержит 1–80
символов Unicode, длительность — целое от 1 до 2147483647 минут, цена строго
положительна и не больше 9999999999.99. Комбинация зоны, названия и длительности
уникальна. `is_active` по умолчанию `true`.

```json
{"zone_id":1,"name":"Стандарт 1 час","duration_minutes":60,"price":150.00,"is_active":true}
```

Пример ответа (ID и даты условные):

```json
{
  "tariff_id": 3,
  "zone_id": 1,
  "name": "Стандарт 1 час",
  "duration_minutes": 60,
  "price": 150,
  "is_active": true,
  "created_at": "2026-11-16T12:00:00Z",
  "updated_at": "2026-11-16T12:00:00Z"
}
```

POST скидки требует `name`, `code`, `discount_type`, `value`, `valid_from`.
Название после обрезки пробелов содержит 1–100 символов, код — 1–40.
Регистр кода сохраняется, уникальность проверяет индекс `UPPER(code)`.
Тип — `percent` либо `fixed`; значение строго больше нуля. Для `percent`
максимум 100, для `fixed` — 9999999999.99: фактическая скидка ограничивается
ценой при применении. Отсутствующий `is_active` означает `true`.

```json
{
  "zone_id": null,
  "name": "Общая скидка 20%",
  "code": "CLUB20",
  "discount_type": "percent",
  "value": 20,
  "max_discount_amount": 200,
  "min_duration_minutes": 60,
  "valid_from": "2026-11-01T00:00:00Z",
  "valid_to": "2027-01-01T00:00:00Z",
  "is_active": true
}
```

`zone_id: null` или отсутствие зоны при создании означает глобальную скидку.
Ненулевая зона должна существовать. `max_discount_amount` — NULL либо сумма
от 0 до 9999999999.99, `min_duration_minutes` — NULL либо целое от 1
до 2147483647. Даты передаются в RFC3339 с часовым поясом и приводятся к UTC
с микросекундной точностью PostgreSQL. Ненулевой `valid_to` должен быть позже
`valid_from` после такого приведения. Будущие и истёкшие скидки можно хранить;
применимость проверяется при старте сессии.

Денежные поля передаются JSON-числами в обычной десятичной записи максимум
с двумя знаками после точки. Строки, экспоненциальная запись, NaN/Infinity,
отрицательные значения и лишние дробные разряды отклоняются. Ноль разрешён
только для `max_discount_amount`. Например, `150.001` и
`1.00000000000000001` не округляются до допустимого значения.
`money.ParseCents` проверяет исходную запись как целое число копеек до
перехода к существующей модели `float64`. Запись в PostgreSQL NUMERIC
использует прежние `money.Format` и `FormatOrNull`.

Оба списка поддерживают `limit` (по умолчанию 50, диапазон 1–100), `offset`
(по умолчанию 0, неотрицательный), `zone_id`, `is_active`. Для скидок есть
также `discount_type`. Значение `is_active` — ровно `true` либо `false`;
без фильтра доступны активные и неактивные записи. Каждый фильтр задаётся
один раз. Пустые страницы возвращаются как `[]`.

- `/api/tariffs?zone_id=1&is_active=true` выбирает тарифы только этой зоны.
- `/api/discounts?zone_id=1&discount_type=percent` включает скидки этой зоны
  **и глобальные** с `zone_id = NULL`. Без фильтра зоны доступны все области.
  Положительный отсутствующий ID не считается ошибкой фильтра; глобальные
  скидки при таком фильтре также остаются в выдаче.

PATCH сохраняет отсутствующие поля и проверяет результат целиком. У тарифа
все пять полей NOT NULL. У скидки NULL разрешён только для `zone_id`,
`max_discount_amount`, `min_duration_minutes`, `valid_to`; явный NULL очищает
значение, отсутствие поля сохраняет его. Например:

```json
{"zone_id":null,"max_discount_amount":null,"min_duration_minutes":null,"valid_to":null}
```

Пустой PATCH, неизвестные поля, запрещённые NULL, неверные JSON-типы,
несколько JSON-значений и тело больше 1 МиБ дают `400`. Изменение только
`valid_from` проверяется вместе с сохранённым `valid_to`.

Существующий расчёт сессии сохраняется: цена тарифа → проверка активности,
зоны, дат и минимальной длительности скидки → процентная или фиксированная
скидка → ограничение `max_discount_amount` и исходной ценой → итог в копейках.
Для цены 300 и скидки 20% сохраняются `base_price=300`, `discount_amount=60`,
`total_price=240`. Скидка не может дать отрицательный итог. При 100% итог
может стать нулевым; используется прежний способ оплаты `free`.

Редактирование не обновляет `sessions`, `payments` и проводки: сессия хранит
снимок `base_price`, `discount_amount`, `total_price`. Новые цены и условия
действуют только на новые сессии. Изменение зоны или длительности тарифа
с любой историей сессий даёт `409`. Название, цена и `is_active` могут
меняться. DELETE тарифа/скидки с историей также даёт `409` через FK;
для сохранения записей используйте `{"is_active":false}`.

Изменения выполняются в транзакции с `FOR UPDATE`. `GetTariffByID` и
`GetDiscountByCode` при запуске сессии удерживают `FOR SHARE` до конца её
транзакции: цена не меняется между Go-расчётом и SQL-проверкой. Миграция
`SQL_Scripts/a05_pricing_locks.sql` добавляет `lock_session_pricing()` и
`trg_lock_session_pricing` перед проверкой новой сессии, включая прямой SQL.
Порядок блокировок: тариф → скидка → место. Расчёты существующего триггера
и платежи не переписываются. Изменение использованного тарифа проверяет
историю отдельным запросом после получения блокировки.

Новая пустая база устанавливается через `SQL_Scripts/install.sql`,
существующая обновляется через `SQL_Scripts/upgrade.sql`; оба включают A05.
Перед обновлением остановите приложение. Пример для своей БД под владельцем
объектов схемы:

```powershell
psql -h localhost -p 5432 -U postgres -d pcclub -v ON_ERROR_STOP=1 -f SQL_Scripts/upgrade.sql
```

| HTTP | Причина |
|---|---|
| `400` | ID, JSON, отсутствующее обязательное поле, запрещённый NULL, пустой PATCH, фильтр или пагинация |
| `404` | Тариф, скидка или целевая зона не найдены |
| `405` | Метод не поддерживается; допустимые методы перечислены в `Allow` |
| `409` | Повтор тарифа/промокода, использование сессиями, конфликт связей или транзакций |
| `422` | Некорректная цена, точность, длительность, название, условия или период действия |
| `500` | Внутренняя ошибка без раскрытия SQL и параметров подключения |

Файлы и функции:

- `internal/service/tariff_usecase.go`, `discount_usecase.go`:
  `NewTariffUseCase`, `NewDiscountUseCase`, методы Create/Get/List/Update/Delete,
  проверки зон, точных сумм, дат и результата частичного изменения.
- `internal/repository/tariff_repository.go`: прежние методы создания и поиска
  переиспользуются; добавлены списки с фильтрами, чтение по ID/`FOR UPDATE`,
  проверка истории тарифа, обновление и удаление.
- `cmd/server/tariff_handlers.go`, `discount_handlers.go`: десять маршрутов,
  DTO, разбор JSON/ID/фильтров, nullable PATCH и безопасные HTTP-ошибки.
- `internal/money`: `ParseCents` проверяет исходную денежную запись;
  существующие способы записи NUMERIC и расчёт сессии сохраняются.
- `internal/di/container.go`, `cmd/server/main.go`: оба UseCase подключаются
  к общему репозиторию/пулу и существующему HTTP-серверу.
- `SQL_Scripts/a05_pricing_locks.sql`, `install.sql`, `upgrade.sql`:
  блокировки цен новых сессий без изменения структуры таблиц.
- `cmd/server/docs/openapi.json`, `docs/index.html`, `docs_handlers_test.go`,
  `docs_browser_test.go`: спецификация и общий Swagger UI.

Путь запроса: HTTP → Handler (формат и параметры) → Service (правила и
транзакция) → Repository (параметризованный SQL) → PostgreSQL → модель →
публичный DTO → JSON и HTTP-статус.

Демонстрация через `http://localhost:8080/swagger/`:

1. В **Zones** создайте зону и используйте возвращённый `zone_id`.
2. В **Tariffs → createTariff** создайте тариф 60 минут за 150; проверьте
   получение, список, фильтры и изменение цены через **updateTariff**.
3. В **Discounts → createDiscount** создайте скидку 20% с началом действия
   в прошлом; проверьте глобальную область и очистку nullable-полей.
4. Для проверки применения используйте существующий `POST /api/sessions`
   с активным клиентом, свободным рабочим местом этой зоны, ID тарифа,
   длительностью 60 и промокодом. При цене 150 и 20% итог — 120.
   A05 сохраняет прежний контракт запуска и не добавляет новый API сессий.
5. Измените цену/скидку: следующая новая сессия использует новые условия,
   старые суммы сохраняются. Для повтора нужен клиент без активной сессии
   и свободное подходящее место. 100% скидка приводит к оплате `free`.
6. Удаление использованных записей или смена зоны/длительности использованного
   тарифа даёт `409`. Отключите через `is_active:false`; неиспользованные
   записи удаляются с `204`.

Пример PowerShell с ID из ответов:

```powershell
$base = 'http://localhost:8080'
$suffix = [guid]::NewGuid().ToString('N')
$zoneBody = @{ name = "A05 demo $suffix" } | ConvertTo-Json
$zone = Invoke-RestMethod -Method Post -Uri "$base/api/zones" -ContentType 'application/json' -Body $zoneBody
$tariffBody = @{
    zone_id = $zone.zone_id; name = 'Standard hour'; duration_minutes = 60; price = 150.00
} | ConvertTo-Json
$tariff = Invoke-RestMethod -Method Post -Uri "$base/api/tariffs" -ContentType 'application/json' -Body $tariffBody
$discountBody = @{
    zone_id = $null; name = 'Club 20 percent'; code = "DEMO$suffix"
    discount_type = 'percent'; value = 20
    valid_from = [datetime]::UtcNow.AddMinutes(-5).ToString('o')
} | ConvertTo-Json
$discount = Invoke-RestMethod -Method Post -Uri "$base/api/discounts" -ContentType 'application/json' -Body $discountBody
Invoke-RestMethod -Uri "$base/api/tariffs?zone_id=$($zone.zone_id)&is_active=true"
Invoke-RestMethod -Uri "$base/api/discounts?zone_id=$($zone.zone_id)&discount_type=percent"
Invoke-RestMethod -Method Patch -Uri "$base/api/discounts/$($discount.discount_id)" `
    -ContentType 'application/json' -Body '{"max_discount_amount":null,"valid_to":null}'
```

Тесты: `internal/service/tariff_usecase_test.go`, `discount_usecase_test.go`,
`pricing_integration_test.go`, тесты денежного парсера, HTTP-тесты обоих
обработчиков и `cmd/server/pricing_api_integration_test.go`.
Интеграционные тесты создают случайно названные отдельные БД;
схема не загружается в базу из `TEST_POSTGRES_URL`.

```powershell
go test ./...
go vet ./...
go build -o bin/pcclub.exe ./cmd/server
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./... -count=1
go vet -tags integration ./...
```

Для PostgreSQL-тестов нужна отдельная тестовая PostgreSQL, роль с `CREATEDB`
и возможностью установить `btree_gist`. Без `TEST_POSTGRES_URL` эти проверки
пропускаются. Авторизация и прочие API сохраняют текущие правила проекта;
новых способов оплаты и нового API сессий A05 не добавляет.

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
HTTP-маршруты. После выполнения A02 в общую спецификацию дополнительно
включены пять операций зон: всего 27 операций в 15 URL-путях. Остальные
маршруты разработчика A в эту спецификацию не добавляются.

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
с отдельным временным профилем и проверяет все операции из текущей спецификации
(27 после A02), наличие маршрутов зон и кнопку Try it out.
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
и бизнес-процессов разработчика A в рамках B12 не расширялся. Отдельная
реализация A02 описана выше.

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

