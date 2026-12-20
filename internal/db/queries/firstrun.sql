-- name: HasSetupData :one
-- Whether the install was set up before first-run setup existed: any rule
-- (of any kind), company choice or source, turned on or not.
SELECT CAST(
    EXISTS (SELECT 1 FROM rules)
    OR EXISTS (SELECT 1 FROM companies)
    OR EXISTS (SELECT 1 FROM sources)
AS INTEGER) AS has_data;
