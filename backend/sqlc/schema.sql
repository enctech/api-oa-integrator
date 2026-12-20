create table logs
(
    id         uuid primary key,
    level      varchar,
    message    varchar,
    fields     jsonb,
    created_at timestamp not null default NOW()
);

create table snb_config
(
    id       uuid primary key,
    name     varchar,
    username varchar,
    password varchar,
    endpoint varchar,
    facility varchar[],
    device   varchar[]
);

create table users
(
    id          uuid primary key,
    name        varchar,
    username    varchar,
    password    varchar,
    permissions varchar[]
);

CREATE TYPE SURCHARGE_TYPE AS ENUM ('percentage', 'exact');

create table integrator_config
(
    id                   uuid primary key,
    client_id            varchar,
    provider_id          int,
    name                 varchar,
    display_name         varchar,
    integrator_name      varchar,
    sp_id                varchar,
    plaza_id_map         json,
    extra                json,
    url                  varchar,
    tax_rate             numeric,
    surcharge            numeric,
    surchange_type       SURCHARGE_TYPE,
    insecure_skip_verify boolean            default false,
    leave_loop_timeout_sec int    not null default 30,
    created_at           timestamp not null default NOW(),
    updated_at           timestamp not null default NOW(),
    deleted_at           timestamp
);

create table oa_transactions
(
    id                    uuid primary key,
    integrator_id         uuid,
    businessTransactionId varchar   not null unique,
    lpn                   varchar,
    customerId            varchar,
    jobId                 varchar,
    facility              varchar,
    device                varchar,
    extra                 jsonb,
    entry_lane            varchar,
    exit_lane             varchar,
    vendor_reference_id   varchar,
    leave_loop_deadline   timestamptz,
    created_at            timestamp not null default NOW(),
    updated_at            timestamp not null default NOW()
);

create table integrator_transactions
(
    id                      uuid primary key,
    business_transaction_id uuid      not null,
    lpn                     varchar,
    integrator_id           uuid,
    status                  varchar,
    amount                  numeric,
    error                   varchar,
    extra                   jsonb,
    tax_data                jsonb,
    created_at              timestamp not null default NOW(),
    updated_at              timestamp not null default NOW(),

    FOREIGN KEY (integrator_id) REFERENCES integrator_config (id)
);
create table integrator_site
(
    id                   uuid primary key,
    integrator_config_id uuid      not null,
    provider_id          int,
    client_id            varchar,
    vendor_location_id   varchar,
    api_key              varchar,
    api_secret           varchar,
    leave_loop_timeout_sec int,
    created_at           timestamp not null default NOW(),
    updated_at           timestamp not null default NOW(),
    lanes                varchar[] not null default '{}'
);

create table integrator_site_facility
(
    site_id              uuid    not null,
    integrator_config_id uuid    not null,
    facility             varchar not null
);
