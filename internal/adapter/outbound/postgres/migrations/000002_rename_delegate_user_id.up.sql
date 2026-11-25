-- Rename user_availability.delegate_id → delegate_user_id so the column name
-- matches the wire name (HTTP responses and UserAvailabilityChanged events
-- already use delegate_user_id). Postgres rewrites idx_user_avail_delegate's
-- definition and partial predicate automatically; the index keeps its name.
ALTER TABLE public.user_availability RENAME COLUMN delegate_id TO delegate_user_id;
