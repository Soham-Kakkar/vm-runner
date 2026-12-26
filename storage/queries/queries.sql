-- name: GetUser :one
SELECT * FROM users WHERE username = ?;

-- name: CreateUser :exec
INSERT INTO users (username, password_hash, role, name, external_id, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: CTFExists :one
SELECT EXISTS (SELECT 1 FROM ctfs WHERE id = ?);

-- name: GetCTF :one
SELECT * FROM ctfs WHERE id = ?;

-- name: ListCTFs :many
SELECT * FROM ctfs ORDER BY id;

-- name: CTFUpdatedAt :one
SELECT updated_at FROM ctfs WHERE id = ?;

-- name: SaveCTF :exec
INSERT INTO ctfs (
    id, title, owner_id, maker, visibility, status, start_time, end_time, vm_config, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    title = excluded.title, owner_id = excluded.owner_id, maker = excluded.maker,
    visibility = excluded.visibility, status = excluded.status, start_time = excluded.start_time,
    end_time = excluded.end_time, vm_config = excluded.vm_config, created_at = excluded.created_at,
    updated_at = excluded.updated_at;

-- name: TouchCTF :exec
UPDATE ctfs SET updated_at = ? WHERE id = ?;

-- name: ListChallenges :many
SELECT * FROM challenges ORDER BY ctf_id, position;

-- name: ListCTFChallenges :many
SELECT * FROM challenges WHERE ctf_id = ? ORDER BY position;

-- name: FindChallengeCTF :one
SELECT ctf_id FROM challenges WHERE id = ? ORDER BY ctf_id LIMIT 1;

-- name: NextChallengePosition :one
SELECT CAST(COALESCE(MAX(position) + 1, 0) AS INTEGER) FROM challenges WHERE ctf_id = ?;

-- name: InsertChallenge :exec
INSERT INTO challenges (
    ctf_id, id, position, title, description, image_id, validator, flag, template,
    question_no, vm_config, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteCTFChallenges :exec
DELETE FROM challenges WHERE ctf_id = ?;

-- name: SaveSession :exec
INSERT INTO sessions (id, snapshot) VALUES (?, ?)
ON CONFLICT (id) DO UPDATE SET snapshot = excluded.snapshot;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = ?;

-- name: ListSessions :many
SELECT * FROM sessions ORDER BY id;

-- name: InsertTelemetry :exec
INSERT INTO telemetry (
    id, ctf_id, session_id, challenge_id, username, last_command, is_correct, awarded, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListTelemetry :many
SELECT * FROM telemetry WHERE ctf_id = ? ORDER BY seq;

-- name: RecordSolve :execrows
INSERT INTO solves (ctf_id, username, challenge_id, solved_at) VALUES (?, ?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: ListScores :many
SELECT username, CAST(COUNT(*) AS INTEGER) AS score, CAST(MAX(solved_at) AS INTEGER) AS last_solved
FROM solves
WHERE ctf_id = ?
GROUP BY username
ORDER BY score DESC, last_solved ASC, username ASC;
