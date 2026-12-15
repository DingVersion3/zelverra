-- name: ListRules :many
SELECT * FROM rules ORDER BY kind, id;

-- name: CountRulesOfKind :one
SELECT COUNT(*) FROM rules WHERE kind = ?;

-- name: GetRule :one
SELECT * FROM rules WHERE id = ?;

-- name: CreateRule :one
INSERT INTO rules (kind, value, norm_value) VALUES (?, ?, ?)
RETURNING *;

-- name: UpdateRule :one
UPDATE rules SET value = ?, norm_value = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = ?
RETURNING *;

-- name: DeleteRule :execrows
DELETE FROM rules WHERE id = ?;

-- name: ListCompanies :many
SELECT * FROM companies ORDER BY name COLLATE NOCASE;

-- name: GetCompanyByNorm :one
SELECT * FROM companies WHERE norm_name = ?;

-- name: CreateCompany :one
INSERT INTO companies (name, norm_name, list) VALUES (?, ?, ?)
RETURNING *;

-- name: MoveCompany :one
UPDATE companies SET name = ?, list = ? WHERE id = ?
RETURNING *;

-- name: DeleteCompany :execrows
DELETE FROM companies WHERE id = ?;

-- name: ListPostingsToFilter :many
-- A batch of postings after an id, with what the rules read: its newest
-- text, and the facts AI extraction read from it under this schema version
-- ('' when there are none).
SELECT p.id, p.company, p.title, p.locations, p.work_modes, p.status,
       p.tier, p.filter_code, p.filter_rule_id, p.filter_detail,
       CAST(COALESCE((SELECT v.description FROM posting_versions v
                      WHERE v.posting_id = p.id ORDER BY v.id DESC LIMIT 1), '') AS TEXT) AS description,
       CAST(COALESCE((SELECT f.facts FROM posting_facts f
                      WHERE f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version)
                        AND f.state = 'done'), '') AS TEXT) AS facts
FROM postings p
WHERE p.id > sqlc.arg(after_id)
ORDER BY p.id
LIMIT sqlc.arg(max_rows);

-- name: GetPostingToFilter :one
-- One posting with what the rules read, as ListPostingsToFilter returns it.
SELECT p.id, p.company, p.title, p.locations, p.work_modes, p.status,
       p.tier, p.filter_code, p.filter_rule_id, p.filter_detail,
       CAST(COALESCE((SELECT v.description FROM posting_versions v
                      WHERE v.posting_id = p.id ORDER BY v.id DESC LIMIT 1), '') AS TEXT) AS description,
       CAST(COALESCE((SELECT f.facts FROM posting_facts f
                      WHERE f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version)
                        AND f.state = 'done'), '') AS TEXT) AS facts
FROM postings p
WHERE p.id = sqlc.arg(id);

-- name: SetPostingFilter :exec
UPDATE postings
SET status = ?, tier = ?, filter_code = ?, filter_rule_id = ?, filter_detail = ?
WHERE id = ?;

-- name: CountFilteredOut :many
-- Open, listed postings the rules hide, by reason.
SELECT filter_code, filter_rule_id, count(*) AS n
FROM postings
WHERE status = 'filtered_out' AND closed_at IS NULL AND duplicate_of IS NULL
GROUP BY filter_code, filter_rule_id;

-- name: CountShown :one
-- Open, listed postings the rules let through (any status but filtered out).
SELECT count(*) FROM postings
WHERE status != 'filtered_out' AND closed_at IS NULL AND duplicate_of IS NULL;

-- name: SearchPostingCompanies :many
-- Company names seen in postings, for picking Tier 1 and blocked companies.
SELECT company, count(*) AS n
FROM postings
WHERE duplicate_of IS NULL AND instr(zelverra_lower(company), sqlc.arg(search)) > 0
GROUP BY company COLLATE NOCASE
ORDER BY n DESC, company COLLATE NOCASE
LIMIT sqlc.arg(max_results);
