# Компьютерный клуб

Учебный REST API на Go и PostgreSQL 18. Можно забронировать компьютер, начать и оплатить игровую сессию, купить товары и посмотреть отчёты. Наличные и карта моделируются записью в БД.

## Запуск

Создайте файл `.env` и задайте в нём два разных случайных пароля: `POSTGRES_PASSWORD` и `APP_DB_PASSWORD`. Затем выполните:

```sh
docker compose up --build --wait
```

Откройте [Swagger](http://localhost:8080/swagger/). Порт можно изменить в `APP_PORT`. Первое развёртывание создаёт схему, загружает демоданные и выдаёт права роли `pcclub_app`. При `COURSE_SEED=false` создаётся пустая схема. API доступно локально и предназначено для учебного показа.

Compose использует проект `pcclub-coursework-simple` со своим томом. Для параллельного запуска двух версий укажите разные порты. Аддитивная [миграция цены](SQL_Scripts/migration_pricing.sql) применяется к базовой схеме этой ветки и сохраняет старые суммы. Инструкция и проверка миграции есть в [плане защиты](docs/defense-guide.md).

Если том уже содержит предыдущую версию `coursework-simple`, обновите схему перед запуском нового API. Старые ожидающие брони сохранят свои интервалы и перейдут в статус `confirmed`.

```sh
docker compose stop app
docker compose up -d --wait db
docker compose exec db psql -X -U pcclub_owner -d pcclub -v upgrade_booking=1 -f /opt/pcclub/SQL_Scripts/install.sql
docker compose up --build --wait
```

## Проверки и импорт

На локальном демостенде:

```sh
go test ./...
docker compose exec db psql -X -U pcclub_owner -d pcclub -f /opt/pcclub/SQL_Scripts/checks.sql
```

Для полной Go-проверки перед `go test ./...` задайте `PC_CLUB_TEST_URL` на отдельную БД с демоданными под ролью `pcclub_app`. Без этой переменной Go пропускает интеграционный тест. Интеграционный тест добавляет контрольные записи; `checks.sql` проверяет ограничения, откаты и три отчёта и откатывает свои изменения. Для ручного запуска Go читает параметры подключения из `DATABASE_URL` или стандартных переменных `PG*`.

```sh
docker compose exec app /app/import-products /app/data/products.csv
```

Импорт принимает CSV с заголовком `sku,name,category,price,stock_quantity`. Колонки идут в указанном порядке. Цена пишется через точку, остаток указывается целым неотрицательным числом. Весь файл проверяется перед записью. Если одна строка конфликтует с БД, откатывается вся загрузка.

Для необязательного замера HTTP на локальном стенде выполните `k6 run tests/load/read.js`. Сценарий только читает данные; в сводке k6 есть RPS, p95 и доля ошибок. Если порт не `8080`, задайте локальный адрес через `BASE_URL`.

- [План защиты и соответствие ТЗ](docs/defense-guide.md)
- [ER-диаграмма и правила модели](docs/database-design.md)
- [Планы запросов и замеры](docs/performance.md)
- [Индивидуальный вклад](docs/contributions.md)
