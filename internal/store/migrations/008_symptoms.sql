-- A row means the user explicitly completed the checklist for this local date.
CREATE TABLE IF NOT EXISTS symptom_diary (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    local_day DATE NOT NULL,
    symptoms TEXT[] NOT NULL,
    circumstances TEXT[] NOT NULL DEFAULT '{}',
    consent_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, local_day)
);
