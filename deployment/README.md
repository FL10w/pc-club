# Развёртывание pc-club

`docker compose up --build -d` запускает PostgreSQL 18 и Go API. Перед запуском
скопируйте `.env.example` в `.env` и замените оба пароля разными случайными
значениями длиной не менее 16 символов. Реальные секреты в Git не добавляются.

Первый запуск пустого тома выполняет `install.sql`, затем при `COURSE_SEED=true`
загружает `coursework_data.sql` и последним создаёт роль `pcclub_app`.
Go подключается этой ограниченной ролью; `pcclub_owner` используется только
при установке и миграциях. База не публикует TCP-порт на хост, API доступно
на `127.0.0.1:8080`. Swagger: `/swagger/`; готовность: `/health`.

```powershell
docker compose config --quiet
docker compose up --build -d
docker compose ps
docker compose logs --tail=100 app db
python scripts/verify_demo.py
docker compose exec app /app/import-products -file /app/data/products.csv
docker compose down
```

Импорт CSV атомарен. Образец содержит уникальные SKU и предназначен для первого
импорта; повтор отклоняется с сохранением прежних данных. `verify_demo.py`
создаёт собственные записи с уникальной меткой и проверяет три бизнес-сценария,
остатки, баланс, отсутствие повторной оплаты и чтение трёх отчётов.

Том `pgdata` сохраняет данные после `docker compose down`. Скрипты первичного
заполнения не запускаются повторно поверх существующего тома. Для обновления:

```powershell
docker compose stop app
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/upgrade.sql
docker compose exec db psql -X -U pcclub_owner -d pcclub -v ON_ERROR_STOP=1 -f /opt/pcclub/SQL_Scripts/app_role.sql
docker compose up -d app
```

Перед обновлением сохраните резервную копию. Изменение пароля в `.env` не
меняет роль в существующей БД само по себе: `app_role.sql` повторно задаёт
пароль из `APP_DB_PASSWORD` и восстанавливает необходимые права. Новые
значения окружения контейнеров применяйте через `docker compose up -d`.
Пароль владельца существующего тома меняется отдельно администратором.

Права приложения проверяются скриптом `SQL_Scripts/tests/app_role_permissions.sql`
в отдельной `pcclub_final_role_*` БД. Рабочую БД для тестов не используйте.
Роль не владеет схемой, не может создавать объекты или переписывать аудит.
Административная `adjust_user_balance` ей недоступна. PostgreSQL-каталоги,
предметные таблицы и VIEW доступны в пределах назначенных прав.

Конфигурация Compose проверена. В проверявшейся среде Docker Engine был выключен,
поэтому сборка образов и фактический старт контейнеров не выдаются за пройденную
проверку. Отдельно выполнены настоящие проверки PostgreSQL, роли и собранного
Go-сервера; итоговый протокол находится в `docs/coursework-compliance.md`.
