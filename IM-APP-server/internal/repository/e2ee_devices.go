package repository

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	E2EEDeviceIntentDomain = "im-app:e2ee:device-intent:v1"
	E2EEDeviceRegister     = "register"
	E2EEDeviceAuthorize    = "authorize"
	E2EEDeviceRevoke       = "revoke"
	maxE2EECurrentDevices  = 8 // Includes pending registrations.
)

var (
	ErrE2EESession      = errors.New("inactive account or business session")
	ErrE2EEInvalid      = errors.New("invalid device operation")
	ErrE2EEForbidden    = errors.New("device operation not permitted")
	ErrE2EENotAvailable = errors.New("E2EE peer not available")
	ErrE2EEConflict     = errors.New("device directory changed or challenge expired")
	ErrE2EECapacity     = errors.New("device directory capacity reached")
)

type E2EEDeviceRepo struct {
	DB           *pgxpool.Pool
	challengeKey []byte
}

func NewE2EEDeviceRepo(db *pgxpool.Pool, jwtSecret string) E2EEDeviceRepo {
	mac := hmac.New(sha256.New, []byte(jwtSecret))
	mac.Write([]byte("im-app:e2ee:device-challenge-key:v1"))
	return E2EEDeviceRepo{DB: db, challengeKey: mac.Sum(nil)}
}

type E2EEDeviceAccount struct {
	UserID            string
	SessionID         string
	CredentialVersion string
}

type E2EEDeviceRequest struct {
	Action        string `json:"action"`
	DeviceID      string `json:"deviceId"`
	ActorDeviceID string `json:"actorDeviceId,omitempty"`
	PublicKey     []byte `json:"publicKey,omitempty"`
}

func validE2EEID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && value == id.String()
}

func (r E2EEDeviceRequest) Valid() bool {
	if !validE2EEID(r.DeviceID) {
		return false
	}
	switch r.Action {
	case E2EEDeviceRegister:
		_, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), r.PublicKey)
		return r.ActorDeviceID == "" && err == nil
	case E2EEDeviceAuthorize, E2EEDeviceRevoke:
		return validE2EEID(r.ActorDeviceID) && len(r.PublicKey) == 0
	default:
		return false
	}
}

type E2EEDeviceChallenge struct {
	ID        string    `json:"challengeId"`
	Payload   []byte    `json:"signingPayload"`
	Token     []byte    `json:"challengeToken"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type e2eeSignedIntent struct {
	Domain        string    `json:"domain"`
	UserID        string    `json:"userId"`
	Action        string    `json:"action"`
	DeviceID      string    `json:"deviceId"`
	ActorDeviceID string    `json:"actorDeviceId"`
	PublicKey     []byte    `json:"publicKey"`
	NewStatus     string    `json:"newStatus"`
	Revision      int64     `json:"revision"`
	ChallengeID   string    `json:"challengeId"`
	ExpiresAt     time.Time `json:"expiresAt"`
}

type E2EEDevice struct {
	ID        string `json:"deviceId"`
	PublicKey []byte `json:"publicKey"`
	Status    string `json:"status"`
}

type E2EEDeviceDirectory struct {
	Revision int64        `json:"revision"`
	Devices  []E2EEDevice `json:"devices"`
}

type E2EEPeerDevice struct {
	ID          string `json:"deviceId"`
	PublicKey   []byte `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"`
}

type E2EEPeerDeviceDirectory struct {
	PeerUserID string           `json:"peerUserId"`
	Revision   int64            `json:"revision"`
	Devices    []E2EEPeerDevice `json:"devices"`
}

const e2eeRevisionSQL = `SELECT COALESCE(MAX(revision), 0) FROM e2ee_device_events WHERE user_id=$1`

// List returns the current devices or, when deviceID is set, one device from
// the same account even if it has been revoked.
func (r E2EEDeviceRepo) List(ctx context.Context, userID, deviceID string) (E2EEDeviceDirectory, error) {
	result := E2EEDeviceDirectory{Devices: []E2EEDevice{}}
	rows, err := r.DB.Query(ctx, `SELECT directory.revision, d.device_id::text, d.public_key, d.status
		FROM (`+e2eeRevisionSQL+`) AS directory(revision)
		LEFT JOIN e2ee_devices d ON d.user_id=$1 AND
			(($2 = '' AND d.status <> 'revoked') OR d.device_id = NULLIF($2, '')::uuid)
		ORDER BY d.device_id`, userID, deviceID)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID, status *string
		var key []byte
		if err := rows.Scan(&result.Revision, &deviceID, &key, &status); err != nil {
			return result, err
		}
		if deviceID != nil {
			result.Devices = append(result.Devices, E2EEDevice{ID: *deviceID, PublicKey: key, Status: *status})
		}
	}
	return result, rows.Err()
}

// PeerDevices returns only an authenticated friend's active device directory.
// Authorization and directory data share one statement snapshot; key-package
// claims recheck the relationship before releasing any package.
func (r E2EEDeviceRepo) PeerDevices(ctx context.Context, account E2EEDeviceAccount, peerUserID string) (E2EEPeerDeviceDirectory, error) {
	result := E2EEPeerDeviceDirectory{PeerUserID: peerUserID, Devices: []E2EEPeerDevice{}}
	if !validE2EEID(peerUserID) || peerUserID == account.UserID {
		return result, ErrE2EEInvalid
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if err := lockE2EEAccount(ctx, tx, account); err != nil {
		return result, err
	}
	rows, err := tx.Query(ctx, `
		WITH peer_access AS (
			SELECT EXISTS(
				SELECT 1 FROM users owner
				JOIN users peer ON peer.id=$2::uuid
				WHERE owner.id=$1::uuid
				  AND owner.status='active'
				  AND owner.canceled_at IS NULL
				  AND peer.status='active'
				  AND peer.canceled_at IS NULL
				  AND NOT EXISTS(
					SELECT 1 FROM user_restrictions r
					WHERE r.user_id=owner.id AND r.type='login' AND r.banned
					  AND (r.until IS NULL OR r.until > NOW())
				  )
				  AND NOT EXISTS(
					SELECT 1 FROM user_restrictions r
					WHERE r.user_id=peer.id AND r.type='login' AND r.banned
					  AND (r.until IS NULL OR r.until > NOW())
				  )
				  AND EXISTS(SELECT 1 FROM friendships f WHERE f.user_id=$1::uuid AND f.friend_id=$2::uuid)
				  AND EXISTS(SELECT 1 FROM friendships f WHERE f.user_id=$2::uuid AND f.friend_id=$1::uuid)
				  AND NOT EXISTS(SELECT 1 FROM user_blocks b WHERE (b.user_id=$1::uuid AND b.blocked_id=$2::uuid)
				      OR (b.user_id=$2::uuid AND b.blocked_id=$1::uuid))
			) AS allowed,
			COALESCE((SELECT MAX(revision) FROM e2ee_device_events WHERE user_id=$2::uuid),0) AS revision
		)
		SELECT peer_access.allowed, peer_access.revision, d.device_id::text, d.public_key, d.status
		FROM peer_access
		LEFT JOIN e2ee_devices d ON peer_access.allowed AND d.user_id=$2::uuid AND d.status='active'
		ORDER BY d.device_id`, account.UserID, peerUserID)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var key []byte
		var allowed bool
		var deviceID, status *string
		if err := rows.Scan(&allowed, &result.Revision, &deviceID, &key, &status); err != nil {
			return result, err
		}
		if !allowed {
			return result, ErrE2EENotAvailable
		}
		if deviceID == nil {
			continue
		}
		device := E2EEPeerDevice{ID: *deviceID, Status: *status}
		device.PublicKey = append([]byte(nil), key...)
		fingerprint := sha256.Sum256(key)
		device.Fingerprint = hex.EncodeToString(fingerprint[:])
		result.Devices = append(result.Devices, device)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

// Serialize updates to each user's directory, including concurrent first enrollments.
// Use the account row so a deletion or credential rotation also serializes with enrollment.
func lockE2EEAccount(ctx context.Context, tx pgx.Tx, account E2EEDeviceAccount) error {
	if err := lockE2EEUser(ctx, tx, account.UserID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrE2EESession
		}
		return err
	}
	return checkE2EESession(ctx, tx, account)
}

func lockE2EEUser(ctx context.Context, tx pgx.Tx, userID string) error {
	var id string
	return tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id=$1 FOR NO KEY UPDATE`, userID).Scan(&id)
}

func checkE2EESession(ctx context.Context, tx pgx.Tx, account E2EEDeviceAccount) error {
	if account.SessionID == "" {
		return ErrE2EESession
	}
	active, err := activeUser(ctx, tx, account.UserID, &account.CredentialVersion)
	if err != nil {
		return err
	}
	if !active {
		return ErrE2EESession
	}
	// Hold a shared lock until completion so a session revocation cannot race the write.
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM auth_sessions
		WHERE user_id=$1 AND id=$2 AND revoked_at IS NULL AND expires_at>clock_timestamp() FOR SHARE`, account.UserID, account.SessionID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrE2EESession
	}
	return err
}

func (r E2EEDeviceRepo) Prepare(ctx context.Context, account E2EEDeviceAccount, pin [32]byte, req E2EEDeviceRequest) (E2EEDeviceChallenge, error) {
	var challenge E2EEDeviceChallenge
	if !req.Valid() {
		return challenge, ErrE2EEInvalid
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return challenge, err
	}
	defer tx.Rollback(ctx)
	if err := lockE2EEAccount(ctx, tx, account); err != nil {
		return challenge, err
	}
	intent := e2eeSignedIntent{Domain: E2EEDeviceIntentDomain, UserID: account.UserID, Action: req.Action,
		DeviceID: req.DeviceID, ActorDeviceID: req.ActorDeviceID, PublicKey: req.PublicKey}
	if err := tx.QueryRow(ctx, e2eeRevisionSQL, account.UserID).Scan(&intent.Revision); err != nil {
		return challenge, err
	}
	if _, err := resolveE2EEIntent(ctx, tx, &intent, pin); err != nil {
		return challenge, err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return challenge, err
	}
	intent.ChallengeID = id.String()
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp() + interval '5 minutes'`).Scan(&intent.ExpiresAt); err != nil {
		return challenge, err
	}
	intent.ExpiresAt = intent.ExpiresAt.UTC()
	payload, err := json.Marshal(intent)
	if err != nil {
		return challenge, err
	}
	token := append(r.challengeMAC(account, payload), payload...)
	return E2EEDeviceChallenge{ID: intent.ChallengeID, Payload: payload, Token: token, ExpiresAt: intent.ExpiresAt}, tx.Commit(ctx)
}

func (r E2EEDeviceRepo) challengeMAC(account E2EEDeviceAccount, payload []byte) []byte {
	mac := hmac.New(sha256.New, r.challengeKey)
	mac.Write([]byte(account.SessionID + ":" + account.CredentialVersion + ":"))
	mac.Write(payload)
	return mac.Sum(nil)
}

func (r E2EEDeviceRepo) Apply(ctx context.Context, account E2EEDeviceAccount, pin [32]byte, action string, token, signature []byte) (int64, error) {
	if len(token) <= sha256.Size || len(token) > 2048 || len(signature) != 64 {
		return 0, ErrE2EEInvalid
	}
	payload := token[sha256.Size:]
	if !hmac.Equal(token[:sha256.Size], r.challengeMAC(account, payload)) {
		return 0, ErrE2EEConflict
	}
	var intent e2eeSignedIntent
	if err := json.Unmarshal(payload, &intent); err != nil || intent.Action != action || intent.Domain != E2EEDeviceIntentDomain || intent.UserID != account.UserID {
		return 0, ErrE2EEInvalid
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err := lockE2EEAccount(ctx, tx, account); err != nil {
		return 0, err
	}
	var revision int64
	var expired bool
	if err := tx.QueryRow(ctx, `SELECT (`+e2eeRevisionSQL+`), clock_timestamp()>=$2`, account.UserID, intent.ExpiresAt).Scan(&revision, &expired); err != nil {
		return 0, err
	}
	if expired || revision != intent.Revision {
		return 0, ErrE2EEConflict
	}
	newStatus := intent.NewStatus
	key, err := resolveE2EEIntent(ctx, tx, &intent, pin)
	if err != nil {
		return 0, err
	}
	if intent.NewStatus != newStatus || !verifyE2EESignature(key, payload, signature) {
		return 0, ErrE2EEForbidden
	}
	if action == E2EEDeviceRegister {
		_, err = tx.Exec(ctx, `INSERT INTO e2ee_devices (user_id, device_id, public_key, status)
			VALUES ($1,$2,$3,$4)`, account.UserID, intent.DeviceID, intent.PublicKey, intent.NewStatus)
	} else {
		_, err = tx.Exec(ctx, `UPDATE e2ee_devices SET status=$3 WHERE user_id=$1 AND device_id=$2`, account.UserID, intent.DeviceID, intent.NewStatus)
	}
	if err != nil {
		return 0, err
	}
	revision++
	if _, err := tx.Exec(ctx, `INSERT INTO e2ee_device_events (user_id, revision, signed_intent, signature)
		VALUES ($1,$2,$3,$4)`, account.UserID, revision, payload, signature); err != nil {
		return 0, err
	}
	return revision, tx.Commit(ctx)
}

// Resolve both the allowed status transition and the required signer under the account lock.
func resolveE2EEIntent(ctx context.Context, tx pgx.Tx, intent *e2eeSignedIntent, pin [32]byte) ([]byte, error) {
	if intent.Action == E2EEDeviceRegister {
		if intent.Revision == 0 {
			if sha256.Sum256(intent.PublicKey) != pin {
				return nil, ErrE2EEForbidden
			}
			intent.NewStatus = "active"
			return intent.PublicKey, nil
		}
		var current int
		var hasActive, alreadyRegistered bool
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE status<>'revoked'),
			COALESCE(bool_or(status='active'), false), COALESCE(bool_or(device_id=$2 OR public_key=$3), false)
			FROM e2ee_devices WHERE user_id=$1`, intent.UserID, intent.DeviceID, intent.PublicKey).Scan(&current, &hasActive, &alreadyRegistered); err != nil {
			return nil, err
		}
		if !hasActive {
			return nil, ErrE2EEForbidden
		}
		if alreadyRegistered {
			return nil, ErrE2EEConflict
		}
		if current >= maxE2EECurrentDevices {
			return nil, ErrE2EECapacity
		}
		intent.NewStatus = "pending"
		return intent.PublicKey, nil
	}

	var key, targetKey []byte
	var status string
	err := tx.QueryRow(ctx, `SELECT actor.public_key, target.public_key, target.status FROM e2ee_devices actor
		JOIN e2ee_devices target ON target.user_id=actor.user_id AND target.device_id=$3
		WHERE actor.user_id=$1 AND actor.device_id=$2 AND actor.status='active'`,
		intent.UserID, intent.ActorDeviceID, intent.DeviceID).Scan(&key, &targetKey, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrE2EEForbidden
	}
	if err != nil {
		return nil, err
	}
	if intent.Action == E2EEDeviceAuthorize && status == "pending" {
		intent.NewStatus = "active"
	} else if intent.Action == E2EEDeviceRevoke && status != "revoked" {
		intent.NewStatus = "revoked"
	} else {
		return nil, ErrE2EEConflict
	}
	intent.PublicKey = targetKey
	return key, nil
}

func verifyE2EESignature(publicKey, payload, sig []byte) bool {
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), publicKey)
	if err != nil {
		return false
	}
	digest := sha256.Sum256(payload)
	return ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}
