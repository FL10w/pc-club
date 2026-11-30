# Компьютерный клуб

Учебный REST API на Go и PostgreSQL 18. Можно забронировать компьютер, начать и оплатить игровую сессию, купить товары и посмотреть отчёты. Наличные и карта моделируются записью в БД.

## Запуск

Скопируйте `.env.example` в `.env` и задайте два разных случайных пароля. Затем выполните:

```sh
docker compose up --build --wait
```

Откройте [Swagger](http://localhost:8080/swagger/). Порт можно изменить в `APP_PORT`. Первое развёртывание создаёт схему, загружает демоданные и выдаёт права роли `pcclub_app`. При `COURSE_SEED=false` создаётся пустая схема. API доступно локально и предназначено для учебного показа.

Compose использует проект `pcclub-coursework-simple` со своим томом. Для параллельного запуска двух версий укажите разные порты. Аддитивная [миграция цены](SQL_Scripts/migration_pricing.sql) применяется к базовой схеме этой ветки и сохраняет старые суммы. Инструкция и проверка миграции есть в [плане защиты](docs/defense-guide.md).

## Проверки и импорт

```sh
go test ./...
go vet ./...
docker compose exec db psql -X -U pcclub_owner -d pcclub -f /opt/pcclub/SQL_Scripts/checks.sql
docker compose exec db psql -X -U pcclub_owner -d pcclub -f /opt/pcclub/SQL_Scripts/queries.sql
docker compose exec app /app/import-products /app/data/products.csv
```

CSV проверяется целиком перед записью. Если одна строка конфликтует с БД, откатывается вся загрузка. Для интеграционного теста задайте `PC_CLUB_TEST_URL` на отдельную установленную БД под ролью `pcclub_app` и выполните `go test ./tests/api -run TestCourseworkAgainstPostgreSQL -count=1 -v`. Тест добавляет контрольные записи. Для ручного запуска Go читает параметры подключения из `DATABASE_URL` или стандартных переменных `PG*`.

- [План демонстрации](docs/defense-guide.md)
- [ER-диаграмма и правила модели](docs/database-design.md)
- [Соответствие исходному ТЗ](docs/coursework-compliance.md)
- [Планы запросов и замеры](docs/performance.md)
- [Пояснительная записка Word](docs/explanatory-note.docx), её [текст](docs/explanatory-note.md) и [индивидуальный вклад](docs/contributions.md)
