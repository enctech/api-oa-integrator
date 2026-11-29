-- 000012 dropped the unique constraint on businesstransactionid, and with it
-- the only index. Every OA step looks up the latest row for its btid, which
-- became a scan of the whole table. Concurrently, so the gates keep writing
-- while it builds; it must stay the only statement in this file.
create index concurrently if not exists idx_oa_transactions_btid_created_at
    on oa_transactions (businesstransactionid, created_at desc);
