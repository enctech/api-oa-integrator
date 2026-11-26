-- Setel issues an API key and secret per site, not per config.
alter table integrator_site
    add column if not exists api_key    varchar,
    add column if not exists api_secret varchar;
