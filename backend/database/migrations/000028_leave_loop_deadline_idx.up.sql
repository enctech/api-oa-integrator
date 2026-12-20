-- Only rows still waiting carry a deadline, so the sweeper's index stays tiny.
-- Concurrently, so the gates keep writing while it builds; it must stay the
-- only statement in this file.
create index concurrently if not exists idx_oa_transactions_leave_loop_deadline
    on oa_transactions (leave_loop_deadline)
    where leave_loop_deadline is not null;
