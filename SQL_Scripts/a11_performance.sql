-- A11: selective place history and the newest operator page of A08 sessions.
-- Availability already uses the existing GiST/UNIQUE indexes. Its covering
-- index candidate was rejected after measurement; see docs/a11-performance.md.
-- Existing constraints and B12 financial indexes stay unchanged.
-- Apply with the server stopped as part of install.sql / upgrade.sql.
BEGIN;

CREATE INDEX IF NOT EXISTS idx_sessions_place_started
    ON public.sessions(place_id, started_at DESC, session_id DESC);

-- The same A08 list without a place filter cannot use a place-leading index
-- to return the newest page. This separate order avoids scanning/sorting all
-- sessions and launching a parallel worker for a 50-row operator page.
CREATE INDEX IF NOT EXISTS idx_sessions_started_id
    ON public.sessions(started_at DESC, session_id DESC);

COMMIT;
