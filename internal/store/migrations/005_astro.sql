-- 005: астрология — дата рождения и солнечный знак пользователя.
ALTER TABLE users ADD COLUMN IF NOT EXISTS birth_date DATE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS sun_sign TEXT;
