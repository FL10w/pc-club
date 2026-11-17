# Демонстрация и подготовка к защите

Ориентир — показать бизнес-сценарии и объяснить их согласованность, а не только
открыть Swagger. Команды создают отдельные демонстрационные записи с уникальной
меткой; их следует выполнять на своей учебной БД. Учётные данные БД не
передаются через HTTP. Запустите проект по [README](../README.md).

Автоматизированный вариант этой демонстрации:
`python scripts/verify_demo.py --base-url http://127.0.0.1:8080`.
Он проверен во временном интеграционном сервере с настоящей PostgreSQL.
Создаются собственные записи, а существующие пользовательские данные не удаляются.

## Перед показом

1. Проверить `/health` и открыть `/swagger/`.
2. Показать [актуальную ER-модель](database-design.md), таблицы и миграции.
3. Объяснить, что Go использует отдельную непривилегированную роль приложения.
4. Подготовить [матрицу ТЗ](coursework-compliance.md), результаты тестов и
   [A11-планы](a11-performance.md). Невыполненные проверки не выдавать за PASS.
5. Проверить, что в репозитории нет рабочего `.env` и секретов подключения.

Для повторяемых HTTP-примеров в PowerShell:

```powershell
$base = 'http://localhost:8080'
$tag = [guid]::NewGuid().ToString('N').Substring(0, 8)
function Send-ClubRequest {
    param([string]$Method, [string]$Path, $Body = $null, [hashtable]$Headers = @{})
    $invokeOptions = @{ Method = $Method; Uri = "$base$Path"; Headers = $Headers }
    if ($null -ne $Body) {
        $invokeOptions.ContentType = 'application/json; charset=utf-8'
        $invokeOptions.Body = $Body | ConvertTo-Json -Depth 6
    }
    Invoke-RestMethod @invokeOptions
}
$zone = Send-ClubRequest POST '/api/zones' @{ name = "Defence $tag" }
$place = Send-ClubRequest POST '/api/places' @{ zone_id = $zone.zone_id; place_number = 1 }
$device = Send-ClubRequest POST '/api/devices' @{ place_id = $place.place_id; cpu = 'Demo CPU'; gpu = 'Demo GPU'; ram_gb = 16 }
$tariff = Send-ClubRequest POST '/api/tariffs' @{ zone_id = $zone.zone_id; name = "Hour $tag"; duration_minutes = 60; price = 150 }
$user = Send-ClubRequest POST '/api/users' @{ username = "def-$tag"; email = "def-$tag@example.test"; password = 'demonstration-only' }
```

Это создание инфраструктуры для следующих трёх сценариев. ID берутся из
ответов сервера; примеры не зависят от конкретных ID в учебном наполнении.

## Сценарий 1: кошелёк и защита от повторного зачисления

```powershell
$walletPath = "/api/users/$($user.user_id)"
$topupHeaders = @{ 'Idempotency-Key' = [guid]::NewGuid().ToString() }
$funding = Send-ClubRequest POST "$walletPath/balance/topups" @{ amount = 500; method = 'card' } $topupHeaders
$repeatedFunding = Send-ClubRequest POST "$walletPath/balance/topups" @{ amount = 500; method = 'card' } $topupHeaders
Send-ClubRequest GET "$walletPath/balance"
Send-ClubRequest GET "$walletPath/transactions"
```

Ожидается баланс **500**, а не 1000. Первый запрос создаёт платёж/проводку;
повтор возвращает прежний результат (`replayed=true`). Объяснить отличие
повторного ключа от нового платежа с новым ключом. Повтор того же ключа
с другой суммой должен дать `409`.

Путь операции: Handler проверяет формат и ключ → Service начинает транзакцию
и блокирует кошелёк → Repository создаёт платёж и проводку → SQL-триггер
меняет баланс и добавляет аудит → COMMIT. Уникальность ссылки и проводки
остаётся защитой даже между несколькими серверами.

## Сценарий 2: бронь → игра → завершение

```powershell
$bookingStart = [DateTimeOffset]::UtcNow.AddSeconds(5)
$bookingEnd = $bookingStart.AddMinutes(62)
$booking = Send-ClubRequest POST '/api/reservations' @{
    user_id = $user.user_id; place_id = $place.place_id
    starts_at = $bookingStart.ToString('o'); ends_at = $bookingEnd.ToString('o')
}
Send-ClubRequest POST "/api/reservations/$($booking.reservation_id)/confirm"
while ([DateTimeOffset]::UtcNow -lt $bookingStart) { Start-Sleep -Milliseconds 200 }
$session = Send-ClubRequest POST '/api/sessions' @{
    user_id = $user.user_id; place_id = $place.place_id; tariff_id = $tariff.tariff_id
    duration_minutes = 60; reservation_id = $booking.reservation_id; payment_method = 'balance'
}
Send-ClubRequest GET "/api/sessions/$($session.session_id)"
Send-ClubRequest GET "/api/reservations/$($booking.reservation_id)"
Send-ClubRequest GET "$walletPath/balance"
Send-ClubRequest POST "/api/sessions/$($session.session_id)/complete"
Send-ClubRequest POST "/api/sessions/$($session.session_id)/complete"
Send-ClubRequest GET "/api/reservations/$($booking.reservation_id)"
```

После старта баланс — **350**, сессия `active`, бронь ещё `confirmed`.
После завершения обе имеют `completed`; повтор завершения даёт `200`
без новой оплаты, изменения `ended_at` и лишнего аудита. Конец брони выбран
с запасом: фактическая сессия целиком должна помещаться в её интервал.
Часы клиента и сервера должны быть согласованы.

Показать запреты: повторный старт активной сессии, занятие этого же места
другим пользователем, отмена использованной брони — `409`. Ошибочные запросы
в PowerShell вызывают исключение `Invoke-RestMethod`; это ожидаемый HTTP-отказ,
а не повод удалять данные вручную.

Важные объяснения:

- `[start,end)` разрешает две соседние брони без пересечения.
- Проверка свободного места A06 не резервирует его; повторная проверка нужна
  внутри транзакции создания брони/сессии.
- EXCLUDE защищает бронь, частичные UNIQUE — активного пользователя/место.
- Общий порядок: пользователь → места по возрастанию ID → бронь/сессия.
- READ COMMITTED после ожидания даёт свежую видимость следующему SQL-запросу.
- `40P01`/`40001` требуют нового запуска всей гарантированно прерванной
  транзакции; обычное пересечение — бизнес-конфликт, который повторять не нужно.

## Сценарий 3: несколько товаров → оплата → склад

```powershell
$drink = Send-ClubRequest POST '/api/products' @{ sku = "DEF-DRINK-$tag"; name = 'Drink'; category = 'demo'; price = 50; stock_quantity = 10 }
$snack = Send-ClubRequest POST '/api/products' @{ sku = "DEF-SNACK-$tag"; name = 'Snack'; category = 'demo'; price = 70; stock_quantity = 10 }
$order = Send-ClubRequest POST '/api/orders' @{
    user_id = $user.user_id
    items = @(@{ product_id = $drink.product_id; quantity = 2 }, @{ product_id = $snack.product_id; quantity = 1 })
}
Send-ClubRequest GET "/api/products/$($drink.product_id)"
Send-ClubRequest POST "/api/orders/$($order.order_id)/pay" @{ payment_method = 'balance' }
Send-ClubRequest GET "/api/orders/$($order.order_id)"
Send-ClubRequest GET "/api/products/$($drink.product_id)"
Send-ClubRequest GET "/api/products/$($snack.product_id)"
Send-ClubRequest GET "$walletPath/balance"
```

При создании заказа остатки ещё **10 и 10**. После оплаты сумма — **170**,
баланс — **180**, остатки — **8 и 9**. Товар списывает SQL-триггер перехода
заказа в `paid`; Go не уменьшает остаток вторым UPDATE. Повтор оплаты — `409`.
Состав оплаченного заказа и сохранённые `unit_price` не изменяются.

Для показа полного отката удобно создать второго пользователя без денег и
попытаться оплатить игру/заказ с его баланса. Ожидается `422`; после отказа
проверяются баланс, история проводок, отсутствие оплаченного заказа/новой
сессии. Более сильные проверки ошибки обязательного аудита и конкурентных
изменений выполняются только в изолированных интеграционных тестах.

## Аналитика через приложение

```powershell
$reportFrom = [uri]::EscapeDataString([DateTimeOffset]::UtcNow.AddDays(-7).ToString('o'))
$reportTo = [uri]::EscapeDataString([DateTimeOffset]::UtcNow.AddMinutes(1).ToString('o'))
$period = "from=$reportFrom&to=$reportTo&limit=50&offset=0"
Send-ClubRequest GET "/api/reports/zone-utilization?$period"
Send-ClubRequest GET "/api/reports/reservation-trends?$period"
Send-ClubRequest GET "/api/reports/tariff-usage?$period"
```

Смысл результатов:

- Загрузка зон — объединённое фактическое занятое время мест за период,
  делённое на вместимость периода. Число мест берётся из текущего справочника;
  история изменения вместимости и графика обслуживания не реконструируется.
- Тренд бронирований — когорты по дате **создания**, с текущими статусами,
  сравнением с предыдущим днём и средним за доступные семь дней. Это не
  ретроспективный журнал количества подтверждённых броней «на конец каждого дня».
- Использование тарифов — старты сессий, сохранённые оплачиваемые минуты,
  число уникальных пользователей и ранжирование; это не финансовая выручка.

Пять финансовых отчётов находятся в `SQL_Scripts/reports.sql`. Перед показом
материализованной выручки уполномоченный владелец выполняет
`REFRESH MATERIALIZED VIEW public.mv_daily_revenue`. Пополнение кошелька не
включается в выручку. Сумма заказа не размножается JOIN с несколькими позициями.

## Аудит, миграции и пакетная загрузка

Через доверенное SQL-подключение показать:

```sql
SELECT audit_id, entity_name, entity_id, operation, changed_at,
       actor_user_id, old_data, new_data
FROM audit_log
WHERE entity_name='reservations'
ORDER BY audit_id DESC LIMIT 10;
```

Для созданной брони есть INSERT, подтверждение и фактическое завершение.
Автор брони при отсутствии подтверждённой личности — NULL; владелец не
подменяет инициатора. Неудачная операция не оставляет событие. История
защищена общим механизмом B11, а не отдельным журналом A.

Показать `upgrade.sql`: миграции не пересоздают рабочие таблицы. Изменение
CHECK цены продукта и добавление обоснованных индексов сохраняют данные;
соответствующие тесты сравнивают снимки до/после повторного обновления.

Для пакетной загрузки используйте локальное окружение роли приложения:
`go run ./cmd/import-products -file data/products.csv`. Строки валидируются,
весь файл создаётся атомарно. Повтор того же примера нарушит уникальность SKU
и не должен частично загрузить файл. Полный контракт — в
[API-руководстве](api-guide.md#финальная-пакетная-загрузка-товаров).

## Показ тестов и EXPLAIN

`TEST_POSTGRES_URL` указывает на отдельное тестовое подключение с CREATEDB;
само приложение не должно работать под этой ролью. Команды полного прогона
приведены в README. Для быстрой демонстрации отдельного класса проверок:

```powershell
go test -tags integration ./internal/service -run 'TestConcurrencyPG|TestTransactionRetryPG' -count=1 -v
```

Объяснить три плана:

1. Поиск мест использует GiST по диапазону и NOT EXISTS. Наличие Seq Scan
   маленькой таблицы не доказывает плохую оптимизацию.
2. История одного места до индекса проверяла 100 475 сессий, после — 20 нужных.
3. Общий список раньше сортировал всю историю, затем стал читать первые
   50 строк по индексу временного порядка.

Числа брать из [фактического отчёта A11](a11-performance.md), с оговоркой
про прогретый кэш. Показать и отвергнутый LATERAL: быстро на первой странице,
медленно при глубоком OFFSET. Не обещать те же миллисекунды на любом сервере.

## Вопросы, на которые нужно уметь ответить

- Почему свободный поиск сам по себе не гарантирует успешную последующую бронь?
- Чем предварительный SELECT отличается от UNIQUE/EXCLUDE при двух клиентах?
- Почему снимок цены не пересчитывается после редактирования тарифа?
- Почему текущий баланс и журнал проводок хранятся отдельно и как сверяются?
- Почему SQL-триггер аудита откатывается вместе с основной операцией?
- Как различаются `409` бизнес-конфликта и временный `503` после исчерпания повторов?
- Почему нельзя автоматически повторять операцию после неизвестного результата COMMIT?
- Чем отличаются VIEW и MATERIALIZED VIEW и кто может выполнить REFRESH?
- Какие функции/триггеры защищают обычную роль, а какие действия требуют администратора?
- Какой запрос и какой индекс каждый участник способен объяснить самостоятельно?

Финальная готовность включает личное понимание. Шаблоны записки и вклада
сами по себе не закрывают требования к индивидуальной защите.
