-- Seconds to wait for ENTRY LEAVE_LOOP after the vehicle is identified before
-- the vendor session is cancelled. A site may override its config's value.
alter table integrator_config
    add column if not exists leave_loop_timeout_sec int not null default 30;
alter table integrator_site
    add column if not exists leave_loop_timeout_sec int;
