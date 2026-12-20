-- When the backend gives up waiting for ENTRY LEAVE_LOOP on this entry and
-- cancels the vendor session. Set on the identification_entry_done row and
-- cleared by the sweeper once it handles the row, so pending waits survive a
-- backend restart. timestamptz, set and compared with the DB clock.
alter table oa_transactions
    add column if not exists leave_loop_deadline timestamptz;
