# A06: проверка плана поиска доступных мест

Проверено на PostgreSQL **18.6** в отдельно созданной случайно названной БД.
После проверки эта БД удалена. Рабочая база и её индексы не изменялись.
Новые индексы для A06 не добавлены: существующий GiST-индекс ограничения
`ex_reservations_no_overlap` использован для временных пересечений, а
`idx_places_zone` — в запросе с фильтром зоны.

Выборка: **5000 мест**, **5000 компьютеров**, **13 504 бронирования**,
**200 активных сессий** и **200 успешных наличных платежей**.
Одна из пяти зон неактивна; часть мест и устройств на обслуживании.
У 50 активных сессий плановое окончание в прошлом. Бронирования находятся
на других местах и не пересекаются между собой на одном месте.
Все ограничения и триггеры работали; сессии и платежи созданы в одной
транзакции. Неправильные состояния ради измерений не использовались.

Для каждого запроса выполнено пять `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)`.
Показаны медианы серверного `Execution Time`; это чтение прогретых данных,
а не измерение HTTP, сети, холодного диска или больших объёмов в production.
Параметры подставлялись в SQL напрямую через psql; подготовленные планы
pgx при другой статистике или распределении данных могут отличаться.

`public.find_available_places` встроена в запрос планировщиком: узла
`Function Scan` нет. Правила остаются в единственной SQL-функции,
внешние ORDER BY/LIMIT/OFFSET участвуют в общем плане.

План использует Anti Join для `NOT EXISTS`: наличие одной конфликтующей
строки исключает место. В приложении нет отдельных запросов для каждого
места или загрузки всех бронирований в память Go.

Общий поиск использует GiST Bitmap Index Scan по временному диапазону;
фильтр зоны дополнительно использует `idx_places_zone`. Индекс
`idx_reservations_place_start` в этих планах не выбран: GiST подходит
к диапазонному условию `&&`. Частичный уникальный индекс
`uq_sessions_one_active_per_place` существует и обеспечивает уникальность,
но на выборке всего из 200 сессий планировщик предпочёл последовательное
чтение для Anti Join. Это не повод дублировать его новым индексом.

OFFSET 2000 требует пропустить 2000 уже подходящих строк. При значительно
больших смещениях цена такого способа пагинации возрастёт; A06 сохраняет
запрошенный контракт limit/offset.

Повторная диагностика: примените `SQL_Scripts/install.sql` к **своей отдельной
пустой тестовой БД**, загрузите набор ниже и выполните
`SQL_Scripts/explain_availability.sql`. Внутри диагностического скрипта
значение `availability_zone_id` задаёт существующую тестовую зону.
Скрипт выполняет только EXPLAIN SELECT, не меняет таблицы и конфигурацию.

Точный набор данных и фактические планы приведены ниже. Все времена
относятся только к этой выборке; универсального ускорения или требований
к максимальной задержке эти результаты не доказывают.

## Результаты измерений

| Query | Median execution, ms | Rows | Shared hits | Shared reads |
|---|---:|---:|---:|---:|
| All zones, LIMIT 50 OFFSET 0 | 4.851 | 50 | 417 | 0 |
| Zone 2, LIMIT 50 OFFSET 0 | 3.164 | 50 | 382 | 0 |
| All zones, LIMIT 50 OFFSET 2000 | 5.319 | 50 | 417 | 0 |

## Проверенный запрос

```sql
SELECT place_id, zone_id, zone_name, place_number, device_id, cpu, gpu, ram_gb
FROM public.find_available_places(
    statement_timestamp() + INTERVAL '30 minutes',
    statement_timestamp() + INTERVAL '90 minutes', NULL)
ORDER BY place_id ASC LIMIT 50 OFFSET 0;
```

### All zones, LIMIT 50 OFFSET 0

```text
Limit; actual rows=50, loops=1
  Result; actual rows=50, loops=1
    Merge Join (Anti); actual rows=50, loops=1
      Merge Join (Anti); actual rows=250, loops=1
        Sort; actual rows=263, loops=1
          Hash Join (Inner); actual rows=3576, loops=1
            Hash Join (Inner); actual rows=4470, loops=1
              Seq Scan on devices; actual rows=4706, loops=1
              Hash; actual rows=4750, loops=1
                Seq Scan on places; actual rows=4750, loops=1
            Hash; actual rows=4, loops=1
              Seq Scan on zones; actual rows=4, loops=1
        Sort; actual rows=14, loops=1
          Bitmap Heap Scan on reservations; actual rows=711, loops=1
            Recheck Cond: ((tstzrange(starts_at, ends_at, '[)'::text) && tstzrange((statement_timestamp() + '00:30:00'::interval), (statement_timestamp() + '01:30:00'::interval), '[)'::text)) AND ((status)::text = ANY ('{pending,confirmed}'::text[])))
            Bitmap Index Scan using ex_reservations_no_overlap; actual rows=711, loops=1
              Index Cond: (tstzrange(starts_at, ends_at, '[)'::text) && tstzrange((statement_timestamp() + '00:30:00'::interval), (statement_timestamp() + '01:30:00'::interval), '[)'::text))
      Sort; actual rows=200, loops=1
        Seq Scan on sessions; actual rows=200, loops=1
Planning Time: 2.428 ms
Execution Time: 4.851 ms
```

### Zone 2, LIMIT 50 OFFSET 0

```text
Limit; actual rows=50, loops=1
  Result; actual rows=50, loops=1
    Merge Join (Anti); actual rows=50, loops=1
      Nested Loop (Inner); actual rows=50, loops=1
        Merge Join (Anti); actual rows=50, loops=1
          Sort; actual rows=64, loops=1
            Hash Join (Inner); actual rows=894, loops=1
              Seq Scan on devices; actual rows=4706, loops=1
              Hash; actual rows=950, loops=1
                Index Scan using idx_places_zone on places; actual rows=950, loops=1
                  Index Cond: (zone_id = '2'::bigint)
          Sort; actual rows=161, loops=1
            Bitmap Heap Scan on reservations; actual rows=711, loops=1
              Recheck Cond: ((tstzrange(starts_at, ends_at, '[)'::text) && tstzrange((statement_timestamp() + '00:30:00'::interval), (statement_timestamp() + '01:30:00'::interval), '[)'::text)) AND ((status)::text = ANY ('{pending,confirmed}'::text[])))
              Bitmap Index Scan using ex_reservations_no_overlap; actual rows=711, loops=1
                Index Cond: (tstzrange(starts_at, ends_at, '[)'::text) && tstzrange((statement_timestamp() + '00:30:00'::interval), (statement_timestamp() + '01:30:00'::interval), '[)'::text))
        Materialize; actual rows=1, loops=50
          Seq Scan on zones; actual rows=1, loops=1
      Sort; actual rows=200, loops=1
        Seq Scan on sessions; actual rows=200, loops=1
Planning Time: 2.323 ms
Execution Time: 3.164 ms
```

### All zones, LIMIT 50 OFFSET 2000

```text
Limit; actual rows=50, loops=1
  Result; actual rows=2050, loops=1
    Merge Join (Anti); actual rows=2050, loops=1
      Merge Join (Anti); actual rows=2250, loops=1
        Sort; actual rows=2797, loops=1
          Hash Join (Inner); actual rows=3576, loops=1
            Hash Join (Inner); actual rows=4470, loops=1
              Seq Scan on devices; actual rows=4706, loops=1
              Hash; actual rows=4750, loops=1
                Seq Scan on places; actual rows=4750, loops=1
            Hash; actual rows=4, loops=1
              Seq Scan on zones; actual rows=4, loops=1
        Sort; actual rows=548, loops=1
          Bitmap Heap Scan on reservations; actual rows=711, loops=1
            Recheck Cond: ((tstzrange(starts_at, ends_at, '[)'::text) && tstzrange((statement_timestamp() + '00:30:00'::interval), (statement_timestamp() + '01:30:00'::interval), '[)'::text)) AND ((status)::text = ANY ('{pending,confirmed}'::text[])))
            Bitmap Index Scan using ex_reservations_no_overlap; actual rows=711, loops=1
              Index Cond: (tstzrange(starts_at, ends_at, '[)'::text) && tstzrange((statement_timestamp() + '00:30:00'::interval), (statement_timestamp() + '01:30:00'::interval), '[)'::text))
      Sort; actual rows=200, loops=1
        Seq Scan on sessions; actual rows=200, loops=1
Planning Time: 2.354 ms
Execution Time: 5.319 ms
```

## Данные для повторения в отдельной пустой тестовой БД

```sql
BEGIN;
INSERT INTO zones(name,is_active) SELECT 'A06 zone '||n,n<5 FROM generate_series(1,5)n;
INSERT INTO users(username,email,password_hash) VALUES ('a06-booker','a06-booker@example.test','test');
INSERT INTO users(username,email,password_hash) SELECT 'a06-player-'||n,'a06-player-'||n||'@example.test','test' FROM generate_series(1,200)n;
INSERT INTO places(zone_id,place_number,status) SELECT ((n-1)/1000)+1,((n-1)%1000)+1,CASE WHEN n%20=0 THEN 'maintenance' ELSE 'active' END FROM generate_series(1,5000)n;
INSERT INTO devices(place_id,cpu,gpu,ram_gb,status) SELECT place_id,'Benchmark CPU','Benchmark GPU',32,CASE WHEN place_id%17=0 THEN 'maintenance' ELSE 'working' END FROM places;
INSERT INTO tariffs(zone_id,name,duration_minutes,price) SELECT zone_id,'hour',60,150 FROM zones;
WITH chosen AS (SELECT p.place_id,p.zone_id,row_number() OVER(ORDER BY p.place_id) rn FROM places p JOIN zones z USING(zone_id) JOIN devices d USING(place_id) WHERE z.is_active AND p.status='active' AND d.status='working' ORDER BY p.place_id LIMIT 200)
INSERT INTO sessions(user_id,place_id,tariff_id,duration_minutes,started_at,planned_end_at,base_price,discount_amount,total_price)
SELECT rn+1,place_id,zone_id,60,CASE WHEN rn<=50 THEN CURRENT_TIMESTAMP-INTERVAL '2 hours' ELSE CURRENT_TIMESTAMP-INTERVAL '10 minutes' END,CASE WHEN rn<=50 THEN CURRENT_TIMESTAMP-INTERVAL '1 hour' ELSE CURRENT_TIMESTAMP+INTERVAL '50 minutes' END,150,0,150 FROM chosen;
INSERT INTO payments(user_id,session_id,amount,purpose,method,status,paid_at) SELECT user_id,session_id,150,'session','cash','succeeded',CURRENT_TIMESTAMP FROM sessions;
INSERT INTO reservations(user_id,place_id,starts_at,ends_at,status)
SELECT 1,p.place_id,CURRENT_TIMESTAMP+g*INTERVAL '1 day'+CASE WHEN p.place_id%4=0 THEN INTERVAL '30 minutes' ELSE INTERVAL '3 hours' END,CURRENT_TIMESTAMP+g*INTERVAL '1 day'+CASE WHEN p.place_id%4=0 THEN INTERVAL '90 minutes' ELSE INTERVAL '4 hours' END,CASE WHEN p.place_id%2=0 THEN 'confirmed' ELSE 'pending' END
FROM places p JOIN zones z USING(zone_id) JOIN devices d USING(place_id) CROSS JOIN generate_series(0,3)g
WHERE z.is_active AND p.status='active' AND d.status='working' AND NOT EXISTS(SELECT 1 FROM sessions s WHERE s.place_id=p.place_id);
COMMIT;
ANALYZE zones; ANALYZE places; ANALYZE devices; ANALYZE users; ANALYZE tariffs; ANALYZE reservations; ANALYZE sessions;
```
