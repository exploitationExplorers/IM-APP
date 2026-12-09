package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const E2EEConversationIntentDomain = "im-app:e2ee:conversation-transcript:v1"

var (
	ErrE2EEProposalUnavailable     = errors.New("conversation proposal unavailable")
	ErrE2EEPolicySchemaUnavailable = errors.New("conversation policy schema unavailable")
	ErrE2EERepositoryUnavailable   = errors.New("conversation policy repository unavailable")
)

type E2EEConversationRepo struct {
	DB *pgxpool.Pool
}

type E2EEConversationProposalRequest struct {
	DeviceID       string `json:"deviceId"`
	PeerUserID     string `json:"peerUserId"`
	TranscriptHash string `json:"transcriptHash"`
}

type e2eeConversationSigningIntent struct {
	Domain                string    `json:"domain"`
	ProposalID            string    `json:"proposalId"`
	ConversationID        string    `json:"conversationId"`
	UserLow               string    `json:"userLow"`
	UserHigh              string    `json:"userHigh"`
	TranscriptHash        string    `json:"transcriptHash"`
	PolicyRevision        int64     `json:"policyRevision"`
	LowDirectoryRevision  int64     `json:"lowDirectoryRevision"`
	HighDirectoryRevision int64     `json:"highDirectoryRevision"`
	ExpiresAt             time.Time `json:"expiresAt"`
}

type E2EEConversationProposal struct {
	ID                    string    `json:"proposalId"`
	ConversationID        string    `json:"conversationId"`
	PeerUserID            string    `json:"peerUserId"`
	TranscriptHash        string    `json:"transcriptHash"`
	PolicyRevision        int64     `json:"policyRevision"`
	LowDirectoryRevision  int64     `json:"lowDirectoryRevision"`
	HighDirectoryRevision int64     `json:"highDirectoryRevision"`
	SigningPayload        []byte    `json:"signingPayload"`
	ExpiresAt             time.Time `json:"expiresAt"`
	Status                string    `json:"status"`
	SignedByMe            bool      `json:"signedByMe"`
}

type E2EEConversationPolicy struct {
	ConversationID        string
	TranscriptHash        string
	PolicyRevision        int64
	LowDirectoryRevision  int64
	HighDirectoryRevision int64
}

func (r E2EEConversationRepo) CreateProposal(ctx context.Context, account E2EEDeviceAccount, req E2EEConversationProposalRequest) (E2EEConversationProposal, error) {
	var result E2EEConversationProposal
	hash, err := decodeE2EETranscriptHash(req.TranscriptHash)
	if err != nil || !validE2EEID(req.DeviceID) || !validE2EEID(req.PeerUserID) || req.PeerUserID == account.UserID {
		return result, ErrE2EEInvalid
	}
	low, high := orderedE2EEUsers(account.UserID, req.PeerUserID)
	proposalID, err := uuid.NewRandom()
	if err != nil {
		return result, err
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if err := lockE2EEPair(ctx, tx, account, low, high); err != nil {
		return result, err
	}
	if err := checkE2EEConversationPair(ctx, tx, low, high); err != nil {
		return result, err
	}
	if _, err := activeE2EEDeviceKey(ctx, tx, account.UserID, req.DeviceID); err != nil {
		return result, err
	}
	var lowRevision, highRevision int64
	if err := tx.QueryRow(ctx, e2eeRevisionSQL, low).Scan(&lowRevision); err != nil {
		return result, err
	}
	if err := tx.QueryRow(ctx, e2eeRevisionSQL, high).Scan(&highRevision); err != nil {
		return result, err
	}
	var policyRevision int64
	err = tx.QueryRow(ctx, `SELECT policy_revision FROM e2ee_conversation_policies WHERE user_low=$1 AND user_high=$2`, low, high).Scan(&policyRevision)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		policyRevision = 1
	} else {
		policyRevision++
	}
	var activeHash []byte
	err = tx.QueryRow(ctx, `SELECT transcript_hash FROM e2ee_conversation_policies
		WHERE user_low=$1 AND user_high=$2 AND low_directory_revision=$3 AND high_directory_revision=$4`, low, high, lowRevision, highRevision).Scan(&activeHash)
	if err == nil && string(activeHash) == string(hash) {
		return result, ErrE2EEConflict
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	expiresAt := time.Now().UTC().Add(5 * time.Minute)
	_, err = tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET status='expired'
		WHERE user_low=$1 AND user_high=$2 AND status='pending'
		AND (expires_at<=clock_timestamp() OR low_directory_revision<>$3 OR high_directory_revision<>$4)`,
		low, high, lowRevision, highRevision)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO e2ee_conversation_proposals
		(id,user_low,user_high,transcript_hash,policy_revision,low_directory_revision,high_directory_revision,expires_at,status,low_device_id,low_signature,high_device_id,high_signature)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'pending',NULL,NULL,NULL,NULL)`, proposalID, low, high, hash, policyRevision, lowRevision, highRevision, expiresAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return result, ErrE2EEConflict
		}
		return result, err
	}
	result, err = readE2EEProposal(ctx, tx, account.UserID, req.PeerUserID, proposalID.String())
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (r E2EEConversationRepo) GetProposal(ctx context.Context, account E2EEDeviceAccount, proposalID string) (E2EEConversationProposal, error) {
	var result E2EEConversationProposal
	if !validE2EEID(proposalID) {
		return result, ErrE2EEInvalid
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if err := checkE2EESession(ctx, tx, account); err != nil {
		return result, err
	}
	var peerID string
	err = tx.QueryRow(ctx, `SELECT CASE WHEN user_low=$2 THEN user_high::text ELSE user_low::text END
		FROM e2ee_conversation_proposals WHERE id=$1 AND $2 IN (user_low,user_high)`, proposalID, account.UserID).Scan(&peerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrE2EEProposalUnavailable
	}
	if err != nil {
		return result, err
	}
	if err := checkE2EEConversationPair(ctx, tx, account.UserID, peerID); err != nil {
		return result, ErrE2EEProposalUnavailable
	}
	result, err = readE2EEProposal(ctx, tx, account.UserID, peerID, proposalID)
	if err != nil {
		return result, err
	}
	if result.Status == "pending" {
		low, high := orderedE2EEUsers(account.UserID, peerID)
		var currentLowRevision, currentHighRevision int64
		if err := tx.QueryRow(ctx, e2eeRevisionSQL, low).Scan(&currentLowRevision); err != nil {
			return result, err
		}
		if err := tx.QueryRow(ctx, e2eeRevisionSQL, high).Scan(&currentHighRevision); err != nil {
			return result, err
		}
		if !result.ExpiresAt.After(time.Now()) || currentLowRevision != result.LowDirectoryRevision || currentHighRevision != result.HighDirectoryRevision {
			if _, err := tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET status='expired' WHERE id=$1`, proposalID); err != nil {
				return result, err
			}
			if err := tx.Commit(ctx); err != nil {
				return result, err
			}
			return E2EEConversationProposal{}, ErrE2EEConflict
		}
	}
	return result, tx.Commit(ctx)
}

func (r E2EEConversationRepo) SignProposal(ctx context.Context, account E2EEDeviceAccount, proposalID, deviceID string, signature []byte) (E2EEConversationProposal, error) {
	var result E2EEConversationProposal
	if !validE2EEID(proposalID) || !validE2EEID(deviceID) || len(signature) != 64 {
		return result, ErrE2EEInvalid
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	var low, high string
	if err := tx.QueryRow(ctx, `SELECT user_low::text,user_high::text FROM e2ee_conversation_proposals WHERE id=$1`, proposalID).Scan(&low, &high); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return result, ErrE2EEProposalUnavailable
		}
		return result, err
	}
	if account.UserID != low && account.UserID != high {
		return result, ErrE2EEProposalUnavailable
	}
	if err := lockE2EEPair(ctx, tx, account, low, high); err != nil {
		return result, err
	}
	if err := checkE2EEConversationPair(ctx, tx, low, high); err != nil {
		return result, err
	}
	var intent e2eeConversationSigningIntent
	var hash []byte
	var expires time.Time
	var status string
	var lowDevice, highDevice *string
	var lowSignature, highSignature []byte
	err = tx.QueryRow(ctx, `SELECT transcript_hash,policy_revision,low_directory_revision,high_directory_revision,expires_at,status,
		low_device_id::text,high_device_id::text,low_signature,high_signature
		FROM e2ee_conversation_proposals WHERE id=$1 FOR UPDATE`, proposalID).
		Scan(&hash, &intent.PolicyRevision, &intent.LowDirectoryRevision, &intent.HighDirectoryRevision, &expires, &status,
			&lowDevice, &highDevice, &lowSignature, &highSignature)
	if err != nil {
		return result, err
	}
	if status == "pending" && !expires.After(time.Now()) {
		if _, err := tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET status='expired' WHERE id=$1`, proposalID); err != nil {
			return result, err
		}
		return result, ErrE2EEConflict
	}
	if status != "pending" && status != "active" {
		return result, ErrE2EEConflict
	}
	var currentLowRevision, currentHighRevision int64
	if err := tx.QueryRow(ctx, e2eeRevisionSQL, low).Scan(&currentLowRevision); err != nil {
		return result, err
	}
	if err := tx.QueryRow(ctx, e2eeRevisionSQL, high).Scan(&currentHighRevision); err != nil {
		return result, err
	}
	if currentLowRevision != intent.LowDirectoryRevision || currentHighRevision != intent.HighDirectoryRevision {
		if status == "pending" {
			if _, err := tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET status='expired' WHERE id=$1`, proposalID); err != nil {
				return result, err
			}
			if err := tx.Commit(ctx); err != nil {
				return result, err
			}
		}
		return result, ErrE2EEConflict
	}
	publicKey, err := activeE2EEDeviceKey(ctx, tx, account.UserID, deviceID)
	if err != nil {
		return result, err
	}
	intent.Domain = E2EEConversationIntentDomain
	intent.ProposalID = proposalID
	intent.UserLow = low
	intent.UserHigh = high
	intent.ConversationID = e2eeConversationID(low, high)
	intent.TranscriptHash = hex.EncodeToString(hash)
	intent.ExpiresAt = expires.UTC()
	payload, err := json.Marshal(intent)
	if err != nil {
		return result, err
	}
	if !verifyE2EESignature(publicKey, payload, signature) {
		return result, ErrE2EEForbidden
	}
	var slotDevice *string
	var slotSignature []byte
	if account.UserID == low {
		slotDevice, slotSignature = lowDevice, lowSignature
	} else {
		slotDevice, slotSignature = highDevice, highSignature
	}
	if slotDevice != nil {
		if *slotDevice != deviceID {
			return result, ErrE2EEConflict
		}
		// A retry may produce a different valid ECDSA signature for the same
		// payload. Keep active policy rows stable; while pending, replace only
		// this participant's signature so the request remains idempotent.
		if status == "pending" && !equalE2EEBytes(slotSignature, signature) {
			if account.UserID == low {
				_, err = tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET low_signature=$2 WHERE id=$1`, proposalID, signature)
			} else {
				_, err = tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET high_signature=$2 WHERE id=$1`, proposalID, signature)
			}
		}
	} else if account.UserID == low {
		_, err = tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET low_device_id=$2,low_signature=$3 WHERE id=$1`, proposalID, deviceID, signature)
	} else {
		_, err = tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET high_device_id=$2,high_signature=$3 WHERE id=$1`, proposalID, deviceID, signature)
	}
	if err != nil {
		return result, err
	}
	if status == "pending" {
		var signedLow, signedHigh bool
		if err := tx.QueryRow(ctx, `SELECT low_signature IS NOT NULL,high_signature IS NOT NULL FROM e2ee_conversation_proposals WHERE id=$1`, proposalID).Scan(&signedLow, &signedHigh); err != nil {
			return result, err
		}
		if signedLow && signedHigh {
			if _, err := tx.Exec(ctx, `INSERT INTO e2ee_conversation_policies
				(user_low,user_high,transcript_hash,policy_revision,low_device_id,high_device_id,low_directory_revision,high_directory_revision,low_signature,high_signature,proposal_id)
				SELECT user_low,user_high,transcript_hash,policy_revision,low_device_id,high_device_id,low_directory_revision,high_directory_revision,low_signature,high_signature,id
				FROM e2ee_conversation_proposals WHERE id=$1
				ON CONFLICT (user_low,user_high) DO UPDATE SET transcript_hash=EXCLUDED.transcript_hash,
				policy_revision=EXCLUDED.policy_revision,low_device_id=EXCLUDED.low_device_id,high_device_id=EXCLUDED.high_device_id,
				low_directory_revision=EXCLUDED.low_directory_revision,high_directory_revision=EXCLUDED.high_directory_revision,
				low_signature=EXCLUDED.low_signature,high_signature=EXCLUDED.high_signature,proposal_id=EXCLUDED.proposal_id,updated_at=clock_timestamp()`, proposalID); err != nil {
				return result, err
			}
			if _, err := tx.Exec(ctx, `UPDATE e2ee_conversation_proposals SET status='active' WHERE id=$1`, proposalID); err != nil {
				return result, err
			}
		}
	}
	result, err = readE2EEProposal(ctx, tx, account.UserID, mapPeerE2EEUser(account.UserID, low, high), proposalID)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (r E2EEConversationRepo) PolicyForSend(ctx context.Context, userA, userB string) (E2EEConversationPolicy, bool, error) {
	var result E2EEConversationPolicy
	if r.DB == nil {
		return result, false, ErrE2EERepositoryUnavailable
	}
	low, high := orderedE2EEUsers(userA, userB)
	var hash []byte
	var resultCurrentLowRevision, resultCurrentHighRevision int64
	err := r.DB.QueryRow(ctx, `SELECT p.transcript_hash,p.policy_revision,p.low_directory_revision,p.high_directory_revision,
		COALESCE((SELECT MAX(revision) FROM e2ee_device_events WHERE user_id=p.user_low),0),
		COALESCE((SELECT MAX(revision) FROM e2ee_device_events WHERE user_id=p.user_high),0)
		FROM e2ee_conversation_policies p WHERE p.user_low=$1 AND p.user_high=$2`, low, high).
		Scan(&hash, &result.PolicyRevision, &result.LowDirectoryRevision, &result.HighDirectoryRevision, &resultCurrentLowRevision, &resultCurrentHighRevision)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, false, nil
	}
	if err != nil {
		// Only a database without either 078 table is eligible for the
		// pre-migration fallback. A partial schema must fail closed.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			var notMigrated bool
			if checkErr := r.DB.QueryRow(ctx, `SELECT to_regclass('e2ee_conversation_policies') IS NULL
				AND to_regclass('e2ee_conversation_proposals') IS NULL`).Scan(&notMigrated); checkErr == nil && notMigrated {
				return result, false, ErrE2EEPolicySchemaUnavailable
			}
		}
		return result, false, err
	}
	result.ConversationID = e2eeConversationID(low, high)
	result.TranscriptHash = hex.EncodeToString(hash)
	if result.LowDirectoryRevision != resultCurrentLowRevision || result.HighDirectoryRevision != resultCurrentHighRevision {
		return result, true, ErrE2EEConflict
	}
	return result, true, nil
}

func readE2EEProposal(ctx context.Context, tx pgx.Tx, userID, peerID, proposalID string) (E2EEConversationProposal, error) {
	var result E2EEConversationProposal
	var intent e2eeConversationSigningIntent
	var hash []byte
	var low, high string
	var expires time.Time
	var lowDevice, highDevice *string
	err := tx.QueryRow(ctx, `SELECT id::text,user_low::text,user_high::text,transcript_hash,policy_revision,
		low_directory_revision,high_directory_revision,expires_at,status,low_device_id::text,high_device_id::text
		FROM e2ee_conversation_proposals WHERE id=$1 AND $2 IN (user_low,user_high)`, proposalID, userID).
		Scan(&result.ID, &low, &high, &hash, &intent.PolicyRevision, &intent.LowDirectoryRevision, &intent.HighDirectoryRevision,
			&expires, &result.Status, &lowDevice, &highDevice)
	if err != nil {
		return result, err
	}
	if userID != low && userID != high || peerID != low && peerID != high || userID == peerID {
		return result, ErrE2EEProposalUnavailable
	}
	result.ConversationID = e2eeConversationID(low, high)
	result.PeerUserID = peerID
	result.TranscriptHash = hex.EncodeToString(hash)
	result.PolicyRevision = intent.PolicyRevision
	result.LowDirectoryRevision = intent.LowDirectoryRevision
	result.HighDirectoryRevision = intent.HighDirectoryRevision
	result.ExpiresAt = expires.UTC()
	result.SignedByMe = (userID == low && lowDevice != nil) || (userID == high && highDevice != nil)
	intent.Domain = E2EEConversationIntentDomain
	intent.ProposalID = result.ID
	intent.ConversationID = result.ConversationID
	intent.UserLow = low
	intent.UserHigh = high
	intent.TranscriptHash = result.TranscriptHash
	intent.ExpiresAt = result.ExpiresAt
	result.SigningPayload, err = json.Marshal(intent)
	return result, err
}

func lockE2EEPair(ctx context.Context, tx pgx.Tx, account E2EEDeviceAccount, low, high string) error {
	for _, userID := range []string{low, high} {
		if userID == account.UserID {
			if err := lockE2EEAccount(ctx, tx, account); err != nil {
				return err
			}
			continue
		}
		var id string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id=$1 FOR NO KEY UPDATE`, userID).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrE2EENotAvailable
			}
			return err
		}
	}
	return nil
}

func checkE2EEConversationPair(ctx context.Context, tx pgx.Tx, low, high string) error {
	var allowed bool
	err := tx.QueryRow(ctx, `SELECT
		low.status='active' AND high.status='active' AND low.canceled_at IS NULL AND high.canceled_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM user_restrictions r WHERE r.user_id IN (low.id,high.id) AND r.type='login' AND r.banned AND (r.until IS NULL OR r.until>clock_timestamp()))
		AND EXISTS (SELECT 1 FROM friendships WHERE user_id=low.id AND friend_id=high.id)
		AND EXISTS (SELECT 1 FROM friendships WHERE user_id=high.id AND friend_id=low.id)
		AND EXISTS (SELECT 1 FROM e2ee_devices WHERE user_id=low.id AND status='active')
		AND EXISTS (SELECT 1 FROM e2ee_devices WHERE user_id=high.id AND status='active')
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id=low.id AND blocked_id=high.id) OR (user_id=high.id AND blocked_id=low.id))
		FROM users low JOIN users high ON high.id=$2 WHERE low.id=$1`, low, high).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed {
		return ErrE2EENotAvailable
	}
	return err
}

func decodeE2EETranscriptHash(value string) ([]byte, error) {
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != value {
		return nil, ErrE2EEInvalid
	}
	return decoded, nil
}

func orderedE2EEUsers(a, b string) (string, string) {
	if a < b {
		return a, b
	}
	return b, a
}

// e2eeConversationID matches OpenIM C2C IDs: strip UUID hyphens first, then
// sort the 32-character identifiers. Clients put the SDK conversation ID on
// the envelope; the webhook rejects ciphertext that does not match this value.
func e2eeConversationID(a, b string) string {
	left := strings.ReplaceAll(a, "-", "")
	right := strings.ReplaceAll(b, "-", "")
	if left > right {
		left, right = right, left
	}
	return "si_" + left + "_" + right
}

func mapPeerE2EEUser(user, low, high string) string {
	if user == low {
		return high
	}
	return low
}

func equalE2EEBytes(a, b []byte) bool { return bytes.Equal(a, b) }
