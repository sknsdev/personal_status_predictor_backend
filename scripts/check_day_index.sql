-- Сравнение дневного индекса с оценками за тот же день.
-- Даты с несколькими оценками имеют тот же вес, что и остальные.
WITH pairs AS (
    SELECT d.user_id, d.local_day, d.day_index, avg(r.value) AS actual
    FROM day_conditions d
    JOIN ratings r ON r.user_id = d.user_id AND r.rated_for = d.local_day
    WHERE d.n_obs >= 4 AND d.day_index IS NOT NULL
    GROUP BY d.user_id, d.local_day, d.day_index
), prior_days AS (
    SELECT p.user_id, p.local_day, r.rated_for, avg(r.value) AS rating
    FROM pairs p
    JOIN ratings r ON r.user_id = p.user_id
        AND r.rated_for < p.local_day AND r.rated_on < p.local_day
    GROUP BY p.user_id, p.local_day, r.rated_for
), baseline AS (
    SELECT user_id, local_day, avg(rating) AS expected
    FROM prior_days
    GROUP BY user_id, local_day
    HAVING count(*) >= 5
)
SELECT user_id, count(*) AS days_checked,
       avg(abs(day_index - actual)) AS index_mae,
       avg(abs(expected - actual)) AS baseline_mae,
       avg(day_index - actual) AS bias
FROM pairs JOIN baseline USING (user_id, local_day)
GROUP BY user_id
ORDER BY user_id;
