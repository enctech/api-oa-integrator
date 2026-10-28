-- The id a vendor issues for a transaction (Setel's sessionId), kept apart
-- from businessTransactionId, which stays ours and is what S&B sees.
alter table oa_transactions
    add column if not exists vendor_reference_id varchar;
