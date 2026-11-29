# Сверка с ТЗ

| Пункт | Где проверять |
|---|---|
| §2. Модель | [ER, 3НФ, функциональные зависимости и ограничения](database-design.md): 13 предметных таблиц, журнал отдельно. |
| §2. Данные и миграция | [Учебный набор](../SQL_Scripts/coursework_data.sql): 1 722 операционные строки. [A11](a11-performance.md): отдельный масштабируемый набор >100 000 строк. [CSV](../cmd/import-products), [обновление схемы](../SQL_Scripts/upgrade.sql). |
| §3. SQL | [Пять финансовых запросов](../SQL_Scripts/reports.sql), [три операционных](../SQL_Scripts/operational_reports.sql), содержательный `NOT EXISTS` в [поиске мест](../SQL_Scripts/a06_availability.sql). `v_active_sessions`, `v_order_totals` и `mv_daily_revenue` с явным `REFRESH`. |
| §§4–5. Логика и транзакции | [Проводка, платёж и склад](../SQL_Scripts/b10_integrity.sql), [заказ](../SQL_Scripts/order_integrity.sql), [аудит](../SQL_Scripts/a10_reservation_audit.sql) и [финансовый аудит](../SQL_Scripts/b11_financial_audit.sql). [Демо, откат и две независимые транзакции](defense-guide.md). |
| §6. Оптимизация | [A11](a11-performance.md) и [B12](postgresql-performance.md): планы, буферы и время до/после, объяснение отсутствия прироста для поиска мест, цена индексов для записи. |
| §7. Приложение | [OpenAPI](../internal/api/swagger/openapi.json): CRUD, фильтры, стабильный порядок, пагинация, три операционных отчёта. [Отдельная роль](../SQL_Scripts/app_role.sql); секреты задаются вне кода. |
| §8. Проверки | [Три отчёта с известными результатами](../internal/service/operational_reports_integration_test.go), [откат](../internal/service/order_payment_integration_test.go), [гонка двух подключений](../tests/api/concurrency_test.go), [права](../SQL_Scripts/tests/app_role_permissions.sql), [Compose](../compose.yaml). |
| §§9–10. Сдача | [Запуск](../README.md), [защита](defense-guide.md), [записка](explanatory-note.md) и [вклад](contributions.md). Последние два — шаблоны, не готовые личные материалы. |

**Фактическая проверка на PostgreSQL 18.7.** Прошли Go-тесты, `go vet`, полный последовательный интеграционный прогон, SQL-проверки прав и финансов. Два обновления сохранили содержимое девяти проверенных таблиц. На пустом томе Compose с локально собранным образом оба сервиса стали `healthy`; дважды прошли три сценария, отдельно проверены аудит и CSV.

Контракт сверён со всеми 60 операциями; Swagger UI проверен в Chromium. Штатная сборка Dockerfile ранее упёрлась в TLS-таймаут Docker Hub. Согласование темы, индивидуальные материалы и подготовку к защите проверяют участники.
