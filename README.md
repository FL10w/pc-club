# pc-club — информационная система компьютерного клуба

Go REST API и PostgreSQL 18: бронирование и игровые сессии, кошелёк, продажа товаров и отчёты.

## Запуск и демо

Скопируйте `.env.example` в `.env` и задайте разные случайные `POSTGRES_PASSWORD` и `APP_DB_PASSWORD` (от 16 символов). Не коммитьте `.env`.

```sh
docker compose up --build --wait
python tests/scripts/verify_demo.py
```

Откройте [Swagger](http://localhost:8080/swagger/). Демо показывает пополнение кошелька, бронь и игровую сессию, заказ и оплату. Если задан другой `APP_PORT`, передайте скрипту `--base-url` с этим портом. API предназначен для локальной демонстрации: полноценной аутентификации нет, порт БД не публикуется.

## Материалы для сдачи

- [ER-модель и ограничения](docs/database-design.md)
- [Что показать на защите](docs/defense-guide.md)
- [Где закрыт каждый пункт ТЗ](docs/coursework-compliance.md)

Путь запроса: [маршрутизатор](internal/api/router.go) → [сервис и транзакция](internal/service) → [репозиторий и SQL](internal/repository). Пустой том получает [схему](SQL_Scripts/install.sql), [учебные данные](SQL_Scripts/coursework_data.sql) при `COURSE_SEED=true` и [роль `pcclub_app`](SQL_Scripts/app_role.sql).

## Обновление существующей базы

Сделайте резервную копию. Схему поверх существующих таблиц не устанавливайте, том не удаляйте.

```sh
docker compose stop app
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/upgrade.sql
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/app_role.sql
docker compose up --build --wait app
```

При смене `APP_DB_PASSWORD` после остановки `app` и правки `.env` сначала обновите окружение `db` через `docker compose up -d --wait db`. Потом примените `app_role.sql` и запустите `app`. Пароль владельца существующей БД меняется отдельно.

## Проверки

```sh
go test ./...
go vet ./...
go test -tags integration ./... -count=1
```

Для интеграции задайте `TEST_POSTGRES_URL` на **отдельную** БД под ролью с `CREATEDB` и возможностью установить `btree_gist`. Без переменной PostgreSQL-тесты пропускаются. `COURSE_PYTHON=python3` включает тест демо-скрипта; `B12_BROWSER_EXECUTABLE` — браузерный тест Swagger.
