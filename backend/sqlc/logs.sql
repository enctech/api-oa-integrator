-- name: CountLogs :one
select count(*)
from logs
where created_at >= sqlc.arg(after)
  and created_at <= sqlc.arg(before);

-- name: CreateLog :execresult
insert into logs (level, message, fields, created_at)
values ($1, $2, $3, $4)
returning *;

-- name: GetLogs :many
select *
from logs
where message like concat('%', sqlc.arg(message)::text, '%')
  and fields::text like concat('%', sqlc.arg(fields)::text, '%')
  and created_at >= sqlc.arg(after)
  and created_at <= sqlc.arg(before)
order by created_at desc
limit $1 offset $2;

-- name: GetJourneyLogs :many
-- A plate's journey steps (logger.Journey), newest first.
select *
from logs
where fields ->> 'lpn' = sqlc.arg(lpn)::text
  and fields ->> 'step' is not null
  and created_at >= sqlc.arg(after)
  and created_at <= sqlc.arg(before)
order by created_at desc
limit 2000;
