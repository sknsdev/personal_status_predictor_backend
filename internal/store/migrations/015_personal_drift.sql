ALTER TABLE forecast_archive
    ADD COLUMN IF NOT EXISTS personal_max_drift DOUBLE PRECISION;
