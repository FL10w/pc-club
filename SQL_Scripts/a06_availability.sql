-- A06: one canonical read-only availability query. No tables/indexes change.
BEGIN;

CREATE OR REPLACE FUNCTION public.find_available_places(
    p_starts_at TIMESTAMPTZ,
    p_ends_at TIMESTAMPTZ,
    p_zone_id BIGINT DEFAULT NULL
)
RETURNS TABLE(
    place_id BIGINT, zone_id BIGINT, zone_name TEXT, place_number INTEGER,
    device_id BIGINT, cpu TEXT, gpu TEXT, ram_gb SMALLINT
)
LANGUAGE sql
STABLE
AS $$
    SELECT p.place_id, p.zone_id, z.name::text, p.place_number,
           d.device_id, d.cpu::text, d.gpu::text, d.ram_gb
      FROM public.places AS p
      JOIN public.zones AS z ON z.zone_id = p.zone_id
      JOIN public.devices AS d ON d.place_id = p.place_id
     WHERE p_starts_at IS NOT NULL
       AND p_ends_at IS NOT NULL
       AND p_ends_at > p_starts_at
       AND (p_zone_id IS NULL OR p.zone_id = p_zone_id)
       AND z.is_active = TRUE
       AND p.status = 'active'
       AND d.status = 'working'
       AND NOT EXISTS (
            SELECT 1 FROM public.reservations AS r
             WHERE r.place_id = p.place_id
               AND r.status IN ('pending', 'confirmed')
               AND pg_catalog.tstzrange(r.starts_at, r.ends_at, '[)')
                   && pg_catalog.tstzrange(p_starts_at, p_ends_at, '[)')
       )
       AND NOT EXISTS (
            SELECT 1 FROM public.sessions AS s
             WHERE s.place_id = p.place_id
               AND s.status = 'active'
               AND pg_catalog.tstzrange(
                       s.started_at,
                       CASE WHEN s.planned_end_at <= pg_catalog.statement_timestamp()
                            THEN NULL::timestamptz ELSE s.planned_end_at END,
                       '[)'
                   ) && pg_catalog.tstzrange(p_starts_at, p_ends_at, '[)')
       )
     ORDER BY p.place_id ASC;
$$;

-- Preserve the existing helper's signature, range error and ordering. It
-- delegates to the canonical query rather than duplicating business rules.
CREATE OR REPLACE FUNCTION public.get_available_places(
    p_starts_at TIMESTAMPTZ,
    p_ends_at TIMESTAMPTZ,
    p_zone_id BIGINT DEFAULT NULL
)
RETURNS TABLE(place_id BIGINT, zone_id BIGINT, place_number INTEGER)
LANGUAGE plpgsql
STABLE
SET search_path = public, pg_catalog
AS $$
BEGIN
    IF p_ends_at <= p_starts_at THEN
        RAISE EXCEPTION 'End time must be later than start time';
    END IF;
    RETURN QUERY
    SELECT f.place_id, f.zone_id, f.place_number
      FROM public.find_available_places(p_starts_at, p_ends_at, p_zone_id) AS f
     ORDER BY f.zone_id, f.place_number;
END;
$$;

COMMIT;
