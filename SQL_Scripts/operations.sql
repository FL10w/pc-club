-- Use the same sum for order details, payment and historical seed data.
CREATE OR REPLACE VIEW v_order_totals AS
SELECT o.order_id, o.user_id, o.status, coalesce(sum(i.quantity*i.unit_price),0) AS total,
       count(i.order_item_id) AS item_count
FROM food_orders o LEFT JOIN order_items i USING(order_id)
GROUP BY o.order_id;

-- Operations changing occupancy take the zone row first. The next SQL statement
-- in a VOLATILE function sees commits made while it was waiting (READ COMMITTED).
CREATE OR REPLACE FUNCTION lock_place_zone(p_place bigint) RETURNS bigint
LANGUAGE plpgsql SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE v_zone bigint;
BEGIN
    IF current_setting('transaction_isolation') <> 'read committed' THEN
        RAISE EXCEPTION 'booking and session operations require READ COMMITTED' USING ERRCODE = '22023';
    END IF;
    SELECT z.zone_id INTO STRICT v_zone FROM zones z
    JOIN places p USING (zone_id) WHERE p.place_id = p_place FOR NO KEY UPDATE OF z;
    RETURN v_zone;
END;
$$;

CREATE OR REPLACE FUNCTION write_place(p_id bigint, p_changes jsonb) RETURNS places
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE p places;
BEGIN
    IF p_id IS NULL THEN
        p := jsonb_populate_record(NULL::places, p_changes);
        PERFORM 1 FROM zones WHERE zone_id = p.zone_id FOR NO KEY UPDATE;
        INSERT INTO places(zone_id, place_number, status)
        VALUES (p.zone_id, p.place_number, coalesce(p.status, 'active')) RETURNING * INTO p;
    ELSE
        PERFORM lock_place_zone(p_id);
        IF p_changes IS NULL THEN
            DELETE FROM places WHERE place_id = p_id RETURNING * INTO STRICT p;
        ELSE
            SELECT * INTO STRICT p FROM places WHERE place_id = p_id;
            IF p_changes ? 'zone_id' AND (p_changes->>'zone_id')::bigint IS DISTINCT FROM p.zone_id THEN
                RAISE EXCEPTION 'place zone cannot change' USING ERRCODE='22023';
            END IF;
            p := jsonb_populate_record(p, p_changes);
            UPDATE places SET place_number = p.place_number, status = p.status
            WHERE place_id = p_id RETURNING * INTO p;
        END IF;
    END IF;
    RETURN p;
END;
$$;

CREATE OR REPLACE FUNCTION find_available_places(p_start timestamptz, p_end timestamptz)
RETURNS SETOF places LANGUAGE sql STABLE
SET search_path = pg_catalog, public, pg_temp AS $$
    SELECT p.* FROM places p JOIN zones z USING(zone_id)
    WHERE p.status = 'active' AND z.is_active
    AND NOT EXISTS (
        SELECT FROM reservations r WHERE r.place_id = p.place_id
        AND r.status = 'confirmed'
        AND tstzrange(r.starts_at,r.ends_at,'[)') && tstzrange(p_start,p_end,'[)')
    )
    AND NOT EXISTS (
        SELECT FROM sessions s WHERE s.place_id = p.place_id AND s.status = 'active'
        AND s.started_at < p_end AND s.planned_end_at > p_start
    );
$$;

CREATE OR REPLACE FUNCTION book_place(p_user bigint, p_place bigint, p_start timestamptz, p_end timestamptz, p_note text)
RETURNS reservations LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE r reservations;
BEGIN
    PERFORM lock_place_zone(p_place);
    IF p_start <= clock_timestamp() OR p_end <= p_start THEN
        RAISE EXCEPTION 'booking must have a future, positive interval' USING ERRCODE='22023';
    END IF;
    PERFORM 1 FROM users WHERE user_id = p_user AND status = 'active' FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'active user required' USING ERRCODE='23514';
    END IF;
    -- EXCLUDE arbitrates competing bookings. This test covers sessions and place status.
    IF NOT EXISTS (
        SELECT FROM places p JOIN zones z USING (zone_id) WHERE p.place_id=p_place
        AND p.status='active' AND z.is_active
        AND NOT EXISTS (SELECT FROM sessions s WHERE s.place_id=p_place AND s.status='active'
                        AND s.started_at < p_end AND s.planned_end_at > p_start)
    ) THEN
        RAISE EXCEPTION 'place unavailable' USING ERRCODE='23P01';
    END IF;
    INSERT INTO reservations(user_id,place_id,starts_at,ends_at,note)
    VALUES (p_user,p_place,p_start,p_end,coalesce(p_note,'')) RETURNING * INTO r;
    RETURN r;
END;
$$;

CREATE OR REPLACE FUNCTION cancel_booking(p_id bigint)
RETURNS reservations LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE r reservations;
BEGIN
    SELECT * INTO STRICT r FROM reservations WHERE reservation_id=p_id;
    PERFORM lock_place_zone(r.place_id);
    UPDATE reservations SET status='cancelled' WHERE reservation_id=p_id AND status='confirmed'
    RETURNING * INTO r;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'only confirmed bookings can be cancelled' USING ERRCODE='23P01';
    END IF;
    RETURN r;
END;
$$;

-- Normative pricing and compatibility checks run before inserting a live session.
CREATE OR REPLACE FUNCTION prepare_session() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE q record; r reservations;
BEGIN
    PERFORM lock_place_zone(NEW.place_id);
    NEW.started_at := clock_timestamp();
    SELECT * INTO q FROM calculate_session_price(NEW.place_id,NEW.tariff_id,NEW.started_at);
    IF NOT FOUND THEN
        RAISE EXCEPTION 'active tariff in the place zone required' USING ERRCODE='23514';
    END IF;
    NEW.duration_minutes := q.duration_minutes;
    NEW.planned_end_at := NEW.started_at + make_interval(mins => q.duration_minutes);
    NEW.base_price := q.base_price;
    NEW.total_price := q.total_price;
    NEW.time_multiplier := q.time_multiplier;
    NEW.occupancy_multiplier := q.occupancy_multiplier;
    NEW.zone_load_percent := q.zone_load_percent;
    IF NEW.reservation_id IS NOT NULL THEN
        SELECT * INTO STRICT r FROM reservations WHERE reservation_id=NEW.reservation_id;
        IF r.status <> 'confirmed' OR r.user_id <> NEW.user_id OR r.place_id <> NEW.place_id
            OR NEW.started_at < r.starts_at OR NEW.planned_end_at > r.ends_at THEN
            RAISE EXCEPTION 'session must fit its confirmed booking' USING ERRCODE='23P01';
        END IF;
    END IF;
    IF EXISTS (
        SELECT FROM reservations b WHERE b.place_id=NEW.place_id
        AND b.status = 'confirmed'
        AND b.reservation_id IS DISTINCT FROM NEW.reservation_id
        AND tstzrange(b.starts_at,b.ends_at,'[)') && tstzrange(NEW.started_at,NEW.planned_end_at,'[)')
    ) THEN
        RAISE EXCEPTION 'session overlaps a booking' USING ERRCODE='23P01';
    END IF;
    RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER price_live_session BEFORE INSERT ON sessions
FOR EACH ROW WHEN (NEW.status='active') EXECUTE FUNCTION prepare_session();

CREATE OR REPLACE FUNCTION start_session(p_user bigint, p_place bigint, p_tariff bigint, p_booking bigint, p_method text)
RETURNS sessions LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE s sessions;
BEGIN
    PERFORM lock_place_zone(p_place);
    PERFORM 1 FROM users WHERE user_id=p_user AND status='active' FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'active user required' USING ERRCODE='23514';
    END IF;
    INSERT INTO sessions(user_id,place_id,tariff_id,reservation_id)
    VALUES (p_user,p_place,p_tariff,p_booking) RETURNING * INTO s;
    INSERT INTO payments(user_id,session_id,amount,method)
    VALUES (p_user,s.session_id,s.total_price,p_method);
    IF p_booking IS NOT NULL THEN
        UPDATE reservations SET status='completed' WHERE reservation_id=p_booking;
    END IF;
    RETURN s;
END;
$$;

CREATE OR REPLACE FUNCTION finish_session(p_id bigint) RETURNS sessions LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE s sessions;
BEGIN
    SELECT * INTO STRICT s FROM sessions WHERE session_id=p_id;
    PERFORM lock_place_zone(s.place_id);
    UPDATE sessions SET status='completed', ended_at=clock_timestamp()
    WHERE session_id=p_id AND status='active' RETURNING * INTO s;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'session is already completed' USING ERRCODE='23P01';
    END IF;
    RETURN s;
END;
$$;

CREATE OR REPLACE FUNCTION create_order(p_user bigint, p_session bigint, p_note text, p_items jsonb)
RETURNS food_orders LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE o food_orders; v_items integer;
BEGIN
    IF jsonb_typeof(p_items) IS DISTINCT FROM 'array'
       OR jsonb_array_length(p_items) NOT BETWEEN 1 AND 50 THEN
        RAISE EXCEPTION 'order needs 1 to 50 products' USING ERRCODE='22023';
    END IF;
    PERFORM 1 FROM users WHERE user_id=p_user AND status='active' FOR SHARE;
    IF NOT FOUND OR (p_session IS NOT NULL AND NOT EXISTS (
        SELECT FROM sessions WHERE session_id=p_session AND user_id=p_user
    )) THEN
        RAISE EXCEPTION 'invalid customer or session' USING ERRCODE='23514';
    END IF;
    INSERT INTO food_orders(user_id,session_id,note)
    VALUES (p_user,p_session,coalesce(p_note,'')) RETURNING * INTO o;
    INSERT INTO order_items(order_id,product_id,quantity,unit_price)
    SELECT o.order_id,p.product_id,i.quantity,p.price
    FROM jsonb_to_recordset(p_items) i(product_id bigint, quantity integer)
    JOIN products p USING (product_id) WHERE p.is_active ORDER BY p.product_id;
    GET DIAGNOSTICS v_items = ROW_COUNT;
    IF v_items <> jsonb_array_length(p_items) THEN
        RAISE EXCEPTION 'order contains an unavailable product' USING ERRCODE='23514';
    END IF;
    RETURN o;
END;
$$;

-- Lock products in ascending ID order. UPDATE rechecks stock after a competing
-- sale releases a row. Any exception rolls back even previously debited items.
CREATE OR REPLACE FUNCTION debit_order_stock() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE item order_items;
BEGIN
    FOR item IN SELECT * FROM order_items WHERE order_id=NEW.order_id ORDER BY product_id LOOP
        UPDATE products SET stock_quantity=stock_quantity-item.quantity
        WHERE product_id=item.product_id AND stock_quantity>=item.quantity AND is_active;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'insufficient stock or inactive product %', item.product_id USING ERRCODE='23P01';
        END IF;
    END LOOP;
    RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER debit_stock_on_payment BEFORE UPDATE OF status ON food_orders
FOR EACH ROW WHEN (OLD.status='new' AND NEW.status='paid') EXECUTE FUNCTION debit_order_stock();

CREATE OR REPLACE FUNCTION restock_product(p_id bigint, p_quantity integer) RETURNS products
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE p products;
BEGIN
    IF p_quantity IS NULL OR p_quantity <= 0 THEN
        RAISE EXCEPTION 'restock quantity must be positive' USING ERRCODE='22023';
    END IF;
    UPDATE products SET stock_quantity=stock_quantity+p_quantity
    WHERE product_id=p_id RETURNING * INTO STRICT p;
    RETURN p;
END;
$$;

CREATE OR REPLACE FUNCTION pay_order(p_id bigint, p_method text) RETURNS food_orders
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE o food_orders; v_total numeric;
BEGIN
    SELECT * INTO STRICT o FROM food_orders WHERE order_id=p_id FOR UPDATE;
    SELECT total INTO v_total FROM v_order_totals WHERE order_id=p_id AND item_count>0;
    IF o.status <> 'new' OR NOT FOUND THEN
        RAISE EXCEPTION 'order is not payable' USING ERRCODE='23P01';
    END IF;
    UPDATE food_orders SET status='paid', paid_at=clock_timestamp()
    WHERE order_id=p_id RETURNING * INTO o;
    INSERT INTO payments(user_id,order_id,amount,method,paid_at)
    VALUES (o.user_id,p_id,v_total,p_method,o.paid_at);
    RETURN o;
END;
$$;

CREATE OR REPLACE FUNCTION cancel_order(p_id bigint) RETURNS food_orders
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE o food_orders;
BEGIN
    SELECT * INTO STRICT o FROM food_orders WHERE order_id=p_id FOR UPDATE;
    IF o.status <> 'new' THEN
        RAISE EXCEPTION 'only new orders can be cancelled' USING ERRCODE='23P01';
    END IF;
    UPDATE food_orders SET status='cancelled' WHERE order_id=p_id RETURNING * INTO o;
    RETURN o;
END;
$$;

-- Both source tables have no secret columns. Audit stays in the same transaction.
CREATE OR REPLACE FUNCTION record_change() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE before_row jsonb := to_jsonb(OLD); after_row jsonb := to_jsonb(NEW);
BEGIN
    INSERT INTO audit_log(entity_name,entity_id,operation,old_data,new_data)
    VALUES (TG_TABLE_NAME,(coalesce(after_row,before_row)->>TG_ARGV[0])::bigint,
            TG_OP,before_row,after_row);
    RETURN NULL;
END;
$$;
CREATE OR REPLACE TRIGGER audit_booking AFTER INSERT OR UPDATE OR DELETE ON reservations
FOR EACH ROW EXECUTE FUNCTION record_change('reservation_id');
CREATE OR REPLACE TRIGGER audit_payment AFTER INSERT OR UPDATE OR DELETE ON payments
FOR EACH ROW EXECUTE FUNCTION record_change('payment_id');
