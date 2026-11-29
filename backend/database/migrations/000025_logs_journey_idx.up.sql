-- The journey page looks up a plate's tagged steps (logger.Journey). Partial,
-- so untagged log lines stay out of it. Concurrently, so logging keeps writing
-- while it builds; it must stay the only statement in this file.
create index concurrently if not exists idx_logs_journey
    on logs ((fields ->> 'lpn'), created_at desc)
    where fields ->> 'step' is not null;
