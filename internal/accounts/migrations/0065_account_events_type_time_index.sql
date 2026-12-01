-- sesame-migration: create-index-concurrently
CREATE INDEX CONCURRENTLY IF NOT EXISTS sesame_account_events_type_time_idx
    ON sesame_account_events (event_type, created_at);
