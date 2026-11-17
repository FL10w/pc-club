# pc-club — информационная система компьютерного клуба

Курсовой проект по дисциплине «Базы данных»: REST API на Go и PostgreSQL.
Система управляет зонами, компьютерами, бронированиями, игровыми сессиями,
кошельками, товарами и заказами. Составные операции выполняются атомарно;
ограничения, аудит и защита конкурентных записей находятся в PostgreSQL.

Подробные контракты и прежние пошаговые примеры сохранены в
[руководстве по API и SQL](docs/api-guide.md). Итоговая проверка требований —
в [матрице соответствия ТЗ](docs/coursework-compliance.md).

## Быстрый запуск через Docker Compose

Нужны Docker Engine с Compose v2. Команды выполняются из корня репозитория:

```powershell
Copy-Item .env.example .env
# Откройте .env и замените оба пароля разными случайными значениями.
docker compose up --build -d
docker compose ps
```

В `.env` обязательны `POSTGRES_PASSWORD` и `APP_DB_PASSWORD` — разные
случайные пароли длиной от 16 символов. В образце они намеренно пустые:
Compose откажется запускаться без настройки. Реальный `.env` не коммитится.
`AUDIT_READ_TOKEN` необязателен: пустой отключает чтение финансового аудита;
для включения нужен токен от 32 печатных ASCII-символов без пробелов.

- Swagger UI: [http://localhost:8080/swagger/](http://localhost:8080/swagger/).
- OpenAPI: [http://localhost:8080/swagger/openapi.json](http://localhost:8080/swagger/openapi.json).
- Проверка сервера: [http://localhost:8080/health](http://localhost:8080/health).
- Логи: `docker compose logs --tail=100 app db`.
- Остановка с сохранением данных: `docker compose down`.

API опубликовано только на `127.0.0.1:${APP_PORT:-8080}`; порт БД на хост
не публикуется. На первом старте устанавливаются схема и миграции, загружается
учебный набор (`COURSE_SEED=true`) и создаётся роль `pcclub_app`.
Владелец схемы `pcclub_owner` не используется Go-сервером.

Первичная инициализация выполняется только для **пустого тома PostgreSQL**.
Для существующей БД используйте обновление, а не пересоздание схемы:

```powershell
docker compose stop app
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/upgrade.sql
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/app_role.sql
docker compose up -d app
```

Изменение `.env` само по себе не меняет пароль уже созданной роли PostgreSQL.
Подробности — в [deployment/README.md](deployment/README.md).

## Запуск без контейнеров

Нужны Go версии из [go.mod](go.mod), PostgreSQL и `psql`.
Проверки выполняются на PostgreSQL 18.6; используется расширение `btree_gist`.

1. Администратор создаёт новую БД и выполняет
   [install.sql](SQL_Scripts/install.sql).
2. Для демонстрационной БД один раз применяется
   [coursework_data.sql](SQL_Scripts/coursework_data.sql).
   На существующей БД вместо установки используется `upgrade.sql`.
3. Администратор задаёт `APP_DB_PASSWORD` и применяет
   [app_role.sql](SQL_Scripts/app_role.sql).
4. Приложение запускается с реквизитами отдельной роли:

```powershell
$env:PGHOST = 'localhost'
$env:PGPORT = '5432'
$env:PGDATABASE = 'pcclub'
$env:PGUSER = 'pcclub_app'
$env:PGPASSWORD = Read-Host 'Пароль роли приложения'
$env:PGSSLMODE = 'disable'
$env:SERVER_ADDR = '127.0.0.1:8080'
go run ./cmd/server
```

Можно вместо `PG*` задать `POSTGRES_URL`; он имеет приоритет. `.env`
автоматически читает Compose, но не локальный Go-процесс. Для приложения
используется `pcclub_app`, не административная роль/владелец схемы.
Сборка: `go build -o bin/pcclub.exe ./cmd/server`.

## Возможности и демонстрация

| Область | Маршруты / механизм |
|---|---|
| Зоны, места, компьютеры | CRUD `/api/zones`, `/api/places`, `/api/devices` |
| Тарифы и скидки | CRUD `/api/tariffs`, `/api/discounts` |
| Свободные места | `GET /api/places/available?starts_at=...&ends_at=...` |
| Бронирования | `/api/reservations`, действия `confirm` / `cancel` |
| Игра | `/api/sessions`, запуск по свободному месту или брони, действие `complete` |
| Пользователи и кошельки | `/api/users`, баланс, пополнение с `Idempotency-Key`, история проводок |
| Товары и заказы | CRUD товаров, пополнение склада, состав заказа, оплата `cash` / `card` / `balance` |
| Аналитика | `GET /api/reports/zone-utilization`, `/reservation-trends`, `/tariff-usage` с `from` / `to`; SQL-отчёты выручки |
| Аудит | Автоматический аудит брони и финансов; защищённое чтение `/api/audit` |

Три завершённых сценария для защиты: **бронирование → игра → завершение**,
**пополнение → оплата с баланса → история**, **заказ нескольких товаров →
оплата → списание склада**. Порядок показа, ожидаемые конфликты и вопросы
собраны в [руководстве к защите](docs/defense-guide.md).

Проверка трёх сценариев одной командой против своей локальной учебной БД:
`python scripts/verify_demo.py`. Скрипт создаёт записи с уникальной меткой и
проверяет повторные запросы, итоговый баланс, проводки, склад и три отчёта.

Полноценной аутентификации пользователей пока нет. Владелец в `user_id`
не подтверждает личность отправителя. Запускайте API в доверенной локальной
среде. Отдельный токен финансового аудита не авторизует остальные маршруты.
Графический интерфейс по ТЗ необязателен: демонстрация выполняется через Swagger.

## Структура

```text
cmd/server/          HTTP-обработчики, маршруты, встроенная OpenAPI/Swagger UI
cmd/import-products/ проверяемая пакетная загрузка товаров из CSV
internal/model/      сущности и типы результатов
internal/repository/ интерфейсы и параметризованные SQL-запросы
internal/service/    проверки, бизнес-сценарии и транзакции
internal/di/         сборка зависимостей и общий пул
internal/database/   DB-абстракция, подключение и выбор изоляции
internal/config/     параметры окружения
SQL_Scripts/         схема, миграции, наполнение, отчёты и SQL-проверки
deployment/          инициализация PostgreSQL и роль приложения
data/                пример входного CSV
docs/                модель, соответствие ТЗ, защита, измерения и API-руководство
scripts/             воспроизводимый эксперимент производительности A11
theory/              исходная PDF-схема; актуальная ER-модель есть в docs
```

Путь запроса: **HTTP → Handler → Service → Repository → PostgreSQL**.
Транзакция передаёт один `database.DB` всем репозиториям операции. Баланс и
склад изменяют SQL-триггеры; Go не выполняет повторное списание. Для ресурсов
применяются общий порядок блокировок, UNIQUE/EXCLUDE и READ COMMITTED.
Обоснование модели, зависимостей, исторических снимков и FK — в
[database-design.md](docs/database-design.md).

## Данные, SQL и производительность

- Учебное наполнение: `SQL_Scripts/coursework_data.sql`, не менее 1000
  предметных строк; отдельная небольшая иллюстрация — `demo_data.sql`.
- Атомарная загрузка CSV:
  `go run ./cmd/import-products -file data/products.csv`.
  Обязательны `sku,name,category,price,stock_quantity`, необязательны
  `description,is_active`. Один файл — одна транзакция: ошибка строки,
  конфликт SKU или ошибка аудита откатывает загрузку целиком. Лимит —
  1000 строк и 4 МиБ; пример рассчитан на однократный импорт (SKU уникальны).
  В контейнере: `docker compose exec app /app/import-products -file /app/data/products.csv`.
- Пять финансовых отчётов: [reports.sql](SQL_Scripts/reports.sql).
- Три операционных отчёта: [operational_reports.sql](SQL_Scripts/operational_reports.sql).
- `v_active_sessions`, `v_order_totals` и `mv_daily_revenue` создаются схемой.
  Материализованная выручка обновляется явно:
  `REFRESH MATERIALIZED VIEW public.mv_daily_revenue` от уполномоченной роли.
- [A11: планы до/после и отвергнутые варианты](docs/a11-performance.md).
- [Финансовые измерения B12](docs/postgresql-performance.md).

Генератор A11 работает в отдельной `pcclub_a11_<UUID>` БД при включённых
ограничениях и триггерах. Это другой набор, чем обычная демонстрация:
100 475 сессий, 163 860 бронирований. История места ускорилась
2.907 → 0.019 мс, общая первая страница — 19.076 → 0.011 мс на сохранённой
прогретой выборке. Изменения поиска мест отклонены из-за отсутствия общей пользы.

## Проверки

```powershell
go test ./...
go vet ./...
go build ./cmd/server
$env:TEST_POSTGRES_URL = 'postgres://test_admin:password@localhost:5432/postgres?sslmode=disable'
go test -tags integration ./... -count=1
```

Для PostgreSQL-тестов нужна отдельная тестовая роль с `CREATEDB` и возможностью
установить `btree_gist`. Каждый тест создаёт случайно названную БД и удаляет
свою. Без `TEST_POSTGRES_URL` проверки БД **пропускаются**; обычный `go test`
не доказывает их выполнение. Дополнительная проверка UI использует
`B12_BROWSER_EXECUTABLE` с путём к Edge/Chrome.

Финальный протокол и ограничения среды фиксируются в
[матрице соответствия](docs/coursework-compliance.md). Наличие Compose-файла
не следует выдавать за выполненный запуск Docker, если демон Docker недоступен.
Точный протокол последней проверки — [final-verification.md](docs/final-verification.md).
Интеграционный прогон прошёл целиком. В этой Windows-среде обычный `go test`
не смог запустить временный `importer.test.exe`; те же unit-тесты отдельно
собраны через `go test -c` и прошли из `bin`. Настройки защиты не менялись.

## Материалы курсовой

- [Соответствие пунктам ТЗ и оставшиеся действия](docs/coursework-compliance.md).
- [Модель, ER-диаграмма, 3НФ и денормализация](docs/database-design.md).
- [Сценарий демонстрации](docs/defense-guide.md).
- [Полное руководство по API и SQL](docs/api-guide.md).
- [Индивидуальный вклад: форма для заполнения](docs/contributions.md).
- [Заготовка пояснительной записки](docs/explanatory-note.md).
- [Редактируемый макет DOCX](docs/explanatory-note.docx) и
  [печатный макет PDF, 7 страниц](docs/explanatory-note.pdf).

ФИО, подтверждение вклада и окончательная вёрстка записок по ГОСТ 7.32-2017
не заменяются исходным кодом. Их нужно оформить каждому участнику перед сдачей;
объём основного текста — не более 20 страниц.
