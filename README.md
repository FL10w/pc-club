# pc-club — информационная система компьютерного клуба

Go REST API и PostgreSQL 18: бронирование и игровые сессии, кошелёк, продажа товаров и отчёты.

**Путь запроса:** [`main.go`](cmd/server/main.go) запускает сервер → [маршрутизатор](internal/api/router.go) выбирает обработчик → [сервис](internal/service) управляет операцией и транзакцией → [репозиторий](internal/repository) выполняет SQL. Сквозные проверки — в [`tests/api`](tests/api).

## Запуск

Скопируйте `.env.example` в `.env` и задайте разные случайные `POSTGRES_PASSWORD` и `APP_DB_PASSWORD` (от 16 символов). Не коммитьте `.env`.

```sh
docker compose up --build --wait
python tests/scripts/verify_demo.py
```

[Swagger](http://localhost:8080/swagger/) · [OpenAPI](internal/api/swagger/openapi.json) · [Готовность](http://localhost:8080/health). По умолчанию API доступен только на `127.0.0.1:8080`, БД не публикует порт. У API нет полноценной аутентификации: используйте доверенную локальную среду.

Пустой том получает [схему](SQL_Scripts/install.sql), [учебные данные](SQL_Scripts/coursework_data.sql) при `COURSE_SEED=true` и [роль `pcclub_app`](SQL_Scripts/app_role.sql). Без Docker примените те же скрипты через `psql` и запустите `go run ./cmd/server` с `POSTGRES_URL` роли приложения. Ей нельзя читать или напрямую писать аудит, менять баланс или выполнять административные корректировки.

## Обновление существующей базы

Сделайте резервную копию. Схему поверх существующих таблиц не устанавливайте, том не удаляйте.

```sh
docker compose stop app
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/upgrade.sql
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/app_role.sql
docker compose up --build --wait app
```

При смене `APP_DB_PASSWORD` после остановки `app` и правки `.env` сначала обновите окружение `db` через `docker compose up -d --wait db`. Потом примените `app_role.sql` и запустите `app`. Пароль владельца существующей БД меняется отдельно.

## Проверки и материалы

```sh
go test ./...
go vet ./...
go test -tags integration ./... -count=1
```

Для интеграции задайте `TEST_POSTGRES_URL` на **отдельную** БД под ролью с `CREATEDB` и возможностью установить `btree_gist`. Без переменной PostgreSQL-тесты пропускаются. `COURSE_PYTHON=python3` включает тест демо-скрипта; `B12_BROWSER_EXECUTABLE` — браузерный тест Swagger.

- [Защита: три сценария, откат и конкурентность](docs/defense-guide.md)
- [ER-модель, зависимости и ограничения](docs/database-design.md)
- [Сверка с ТЗ и фактические проверки](docs/coursework-compliance.md)
- [Производительность A11](docs/a11-performance.md) · [B12](docs/postgresql-performance.md)
- [Шаблон вклада](docs/contributions.md) · [Шаблон записки](docs/explanatory-note.md) · [DOCX](docs/explanatory-note.docx) · [PDF](docs/explanatory-note.pdf)
