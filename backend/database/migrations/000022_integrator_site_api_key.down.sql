alter table integrator_site
    drop column if exists api_key,
    drop column if exists api_secret;
