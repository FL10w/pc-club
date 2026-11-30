\set ON_ERROR_STOP on

-- 1. Available places for the next hour, with equipment and zone.
SELECT z.name, p.place_number, d.cpu, d.gpu
FROM find_available_places(now(),now()+interval '1 hour') p
JOIN zones z USING(zone_id) LEFT JOIN devices d USING(place_id)
ORDER BY z.name,p.place_number;

-- 2. Customers who booked repeatedly this month.
SELECT u.user_id,u.username,count(*) AS bookings
FROM users u JOIN reservations r USING(user_id)
WHERE r.starts_at >= now()-interval '30 days' AND r.status <> 'cancelled'
GROUP BY u.user_id HAVING count(*) >= 2 ORDER BY bookings DESC,u.user_id;

-- 3. Active products that have never been sold.
SELECT p.product_id,p.sku,p.name FROM products p
WHERE p.is_active AND NOT EXISTS (
    SELECT FROM order_items i JOIN food_orders o USING(order_id)
    WHERE i.product_id=p.product_id AND o.status='paid'
) ORDER BY p.sku;

-- 4. Open orders with the amount currently due.
SELECT v.order_id,u.username,v.total
FROM v_order_totals v JOIN users u USING(user_id)
WHERE v.status='new' ORDER BY v.order_id;

-- 5. Live occupancy and projected time a place will free up.
SELECT z.name,p.place_number,s.planned_end_at
FROM sessions s JOIN places p USING(place_id) JOIN zones z USING(zone_id)
WHERE s.status='active' ORDER BY s.planned_end_at,p.place_id;

-- 6. Ranked zone utilization with occupied and capacity minutes.
SELECT * FROM report_zone_utilization(now()-interval '7 days',now()) ORDER BY rank,zone_id;

-- 7. Daily booking cohorts, day-to-day changes and 7-day average.
SELECT * FROM report_reservation_trends(now()-interval '7 days',now()) ORDER BY day,zone_id;

-- 8. Tariff popularity with customer counts, ranks and share.
SELECT * FROM report_tariff_usage(now()-interval '30 days',now()) ORDER BY rank,tariff_id;

-- 9. Daily revenue trend summarized from the materialized view.
WITH daily AS (SELECT day,sum(revenue) AS revenue FROM mv_daily_revenue GROUP BY day)
SELECT day,revenue,revenue-lag(revenue) OVER (ORDER BY day) AS change,
       round(avg(revenue) OVER (ORDER BY day ROWS BETWEEN 6 PRECEDING AND CURRENT ROW),2) AS avg_last_7_days_with_sales
FROM daily ORDER BY day;
