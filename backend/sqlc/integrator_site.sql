-- name: GetSitesByConfig :many
select s.*,
       coalesce(
                       array_agg(f.facility order by f.facility)
                       filter (where f.facility is not null),
                       '{}'
       )::varchar[] as facilities
from integrator_site s
         left join integrator_site_facility f on f.site_id = s.id
where s.integrator_config_id = $1
group by s.id
order by s.created_at;

-- name: CreateSite :one
insert into integrator_site (id, integrator_config_id, provider_id, client_id, vendor_location_id, api_key, api_secret,
                             leave_loop_timeout_sec, lanes)
values (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8)
returning *;

-- name: AddSiteFacility :exec
insert into integrator_site_facility (site_id, integrator_config_id, facility)
values ($1, $2, $3);

-- name: DeleteSitesByConfig :exec
-- The form submits every site at once, so a save replaces the whole set.
delete
from integrator_site
where integrator_config_id = $1;

-- name: GetVendorsByFacility :many
-- Every live config with a site owning the facility, joined to that site.
-- Facilities are unique per config, so each config appears at most once.
-- If any site there lists the entry lane, only sites listing it are returned;
-- otherwise only sites without lanes, so a lane-limited site never serves
-- other lanes and takes its lanes away from the facility-wide sites.
select sqlc.embed(c), sqlc.embed(s)
from integrator_site_facility f
         join integrator_site s on s.id = f.site_id
         join integrator_config c on c.id = s.integrator_config_id
where f.facility = sqlc.arg(facility)
  and c.deleted_at is null
  and case
          when exists (select 1
                       from integrator_site_facility f2
                                join integrator_site s2 on s2.id = f2.site_id
                                join integrator_config c2 on c2.id = s2.integrator_config_id
                       where f2.facility = sqlc.arg(facility)
                         and c2.deleted_at is null
                         and sqlc.arg(lane)::text = any (s2.lanes))
              then sqlc.arg(lane)::text = any (s.lanes)
          else cardinality(s.lanes) = 0
    end;

-- name: GetVendorByConfigAndFacility :one
select sqlc.embed(c), sqlc.embed(s)
from integrator_site_facility f
         join integrator_site s on s.id = f.site_id
         join integrator_config c on c.id = s.integrator_config_id
where c.id = sqlc.arg(config_id)
  and f.facility = sqlc.arg(facility)
  and c.deleted_at is null;
