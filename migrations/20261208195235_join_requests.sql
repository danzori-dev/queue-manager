-- +goose Up
CREATE TABLE join_requests
(
    seq integer PRIMARY KEY AUTOINCREMENT,
    callback_query_id text NOT NULL UNIQUE,
    event_id integer NOT NULL,
    user_id integer NOT NULL,
    username text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'applied', 'failed')),
    finished_at integer NULL
);

CREATE INDEX join_requests_pending_event_id_seq_idx ON join_requests (event_id, seq) WHERE status = 'pending';

-- +goose Down
DROP TABLE join_requests;