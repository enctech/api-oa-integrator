-- Entry lanes a site is limited to. Empty, the default, serves every lane of
-- its facilities. When a site at a facility lists the entry lane, only sites
-- listing it verify that entry; the other sites there do not see it. This
-- lets a test config take one lane without touching the live ones.
alter table integrator_site
    add column if not exists lanes varchar[] not null default '{}';
