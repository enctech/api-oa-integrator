alter table integrator_site
    drop column if exists leave_loop_timeout_sec;
alter table integrator_config
    drop column if exists leave_loop_timeout_sec;
