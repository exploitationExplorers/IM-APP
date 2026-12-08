package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	E2EEPackageUploadDomain = "im-app:e2ee:mls-package-upload:v1"
	E2EEPackageClaimDomain  = "im-app:e2ee:mls-package-claim:v1"
	maxE2EEPackageBytes     = 8192
)

var ErrE2EEPackageUnavailable = errors.New("no eligible key package")

type E2EEPackageUpload struct {
	DeviceID  string `json:"deviceId"`
	Package   []byte `json:"keyPackage"`
	ExpiresAt int64  `json:"expiresAt"`
	Signature []byte `json:"signature"`
}

// E2EEPackageStored is the public result of an upload. Available is the number
// of this device's unclaimed, unexpired packages after the write.
type E2EEPackageStored struct {
	PackageHash string
	Available   int
}

type E2EEPackageClaim struct {
	DeviceID           string `json:"deviceId"`
	PeerUserID         string `json:"peerUserId"`
	PeerDeviceID       string `json:"peerDeviceId"`
	PeerKeyFingerprint string `json:"peerKeyFingerprint"`
	RequestID          string `json:"requestId"`
	ProofExpiresAt     int64  `json:"proofExpiresAt"`
	Signature          []byte `json:"signature"`
}

type E2EEClaimedPackage struct {
	UserID    string `json:"userId"`
	DeviceID  string `json:"deviceId"`
	DeviceKey []byte `json:"devicePublicKey"`
	Package   []byte `json:"keyPackage"`
	ExpiresAt int64  `json:"expiresAt"`
	Signature []byte `json:"signature"`
}

// All signed fields are restricted to ASCII domains, UUIDs, decimal integers and hex digests.
func packageSignaturePayload(fields ...string) []byte {
	payload, _ := json.Marshal(fields)
	return payload
}

func (r E2EEDeviceRepo) UploadPackage(ctx context.Context, account E2EEDeviceAccount, req E2EEPackageUpload) (E2EEPackageStored, error) {
	var stored E2EEPackageStored
	if !validE2EEID(req.DeviceID) || len(req.Package) == 0 || len(req.Package) > maxE2EEPackageBytes || len(req.Signature) != 64 {
		return stored, ErrE2EEInvalid
	}
	hash := sha256.Sum256(req.Package)
	digest := hex.EncodeToString(hash[:])
	payload := packageSignaturePayload(E2EEPackageUploadDomain, account.UserID, req.DeviceID, digest, strconv.FormatInt(req.ExpiresAt, 10))
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return stored, err
	}
	defer tx.Rollback(ctx)
	if err := lockE2EEAccount(ctx, tx, account); err != nil {
		return stored, err
	}
	key, err := activeE2EEDeviceKey(ctx, tx, account.UserID, req.DeviceID)
	if err != nil {
		return stored, err
	}
	if !verifyE2EESignature(key, payload, req.Signature) {
		return stored, ErrE2EEForbidden
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return stored, err
	}
	if req.ExpiresAt <= now.Unix() || req.ExpiresAt > now.Add(7*24*time.Hour).Unix() {
		return stored, ErrE2EEInvalid
	}
	// Use a separate statement after ON CONFLICT so a concurrent winning upload is visible.
	var uploadedLastDay, available int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE uploaded_at>$3::timestamptz-interval '1 day'),
		COUNT(*) FILTER (WHERE expires_at>$3 AND claimed_at IS NULL)
		FROM e2ee_key_packages WHERE user_id=$1 AND device_id=$2`, account.UserID, req.DeviceID, now).Scan(&uploadedLastDay, &available); err != nil {
		return stored, err
	}
	if uploadedLastDay < 32 && available < 8 {
		tag, err := tx.Exec(ctx, `INSERT INTO e2ee_key_packages(package_hash,user_id,device_id,wire_data,upload_signature,expires_at)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (package_hash) DO NOTHING`, hash[:], account.UserID, req.DeviceID, req.Package, req.Signature, time.Unix(req.ExpiresAt, 0))
		if err != nil {
			return stored, err
		}
		if tag.RowsAffected() == 1 {
			stored.PackageHash = digest
			stored.Available = available + 1
			return stored, tx.Commit(ctx)
		}
	}
	var same bool
	err = tx.QueryRow(ctx, `SELECT user_id=$2 AND device_id=$3 AND expires_at=$4
		FROM e2ee_key_packages WHERE package_hash=$1`, hash[:], account.UserID, req.DeviceID, time.Unix(req.ExpiresAt, 0)).Scan(&same)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return stored, ErrE2EECapacity
	case err != nil:
		return stored, err
	case !same:
		return stored, ErrE2EEConflict
	default:
		stored.PackageHash = digest
		stored.Available = available
		return stored, tx.Commit(ctx)
	}
}

func (r E2EEDeviceRepo) ClaimPackage(ctx context.Context, account E2EEDeviceAccount, req E2EEPackageClaim) (E2EEClaimedPackage, error) {
	var result E2EEClaimedPackage
	fingerprint, err := hex.DecodeString(req.PeerKeyFingerprint)
	if err != nil || len(fingerprint) != sha256.Size || hex.EncodeToString(fingerprint) != req.PeerKeyFingerprint ||
		!validE2EEID(req.DeviceID) || !validE2EEID(req.PeerUserID) || req.PeerUserID == account.UserID ||
		!validE2EEID(req.PeerDeviceID) || !validE2EEID(req.RequestID) || len(req.Signature) != 64 {
		return result, ErrE2EEInvalid
	}
	if account.SessionID == "" {
		return result, ErrE2EESession
	}
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	// Reciprocal claims and device revocations take account locks in a consistent order.
	first, second := account.UserID, req.PeerUserID
	if first > second {
		first, second = second, first
	}
	for _, userID := range []string{first, second} {
		if err := lockE2EEUser(ctx, tx, userID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return result, ErrE2EEForbidden
			}
			return result, err
		}
	}
	if err := checkE2EESession(ctx, tx, account); err != nil {
		return result, err
	}
	key, err := activeE2EEDeviceKey(ctx, tx, account.UserID, req.DeviceID)
	if err != nil {
		return result, err
	}
	payload := packageSignaturePayload(E2EEPackageClaimDomain, account.UserID, account.SessionID, req.DeviceID, req.PeerUserID,
		req.PeerDeviceID, req.PeerKeyFingerprint, req.RequestID, strconv.FormatInt(req.ProofExpiresAt, 10))
	if !verifyE2EESignature(key, payload, req.Signature) {
		return result, ErrE2EEForbidden
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return result, err
	}
	if req.ProofExpiresAt <= now.Unix() || req.ProofExpiresAt > now.Add(5*time.Minute).Unix() {
		return result, ErrE2EEInvalid
	}
	if err := checkE2EEPeer(ctx, tx, account.UserID, req.PeerUserID); err != nil {
		return result, err
	}
	peerKey, err := activeE2EEDeviceKey(ctx, tx, req.PeerUserID, req.PeerDeviceID)
	if err != nil {
		return result, err
	}
	peerDigest := sha256.Sum256(peerKey)
	if !bytes.Equal(peerDigest[:], fingerprint) {
		return result, ErrE2EEForbidden
	}
	result.DeviceKey = peerKey
	var expires time.Time
	err = tx.QueryRow(ctx, `SELECT user_id::text, device_id::text, wire_data, expires_at, upload_signature
		FROM e2ee_key_packages WHERE claimant_user_id=$1 AND claimant_device_id=$2 AND claim_id=$3`, account.UserID, req.DeviceID, req.RequestID).
		Scan(&result.UserID, &result.DeviceID, &result.Package, &expires, &result.Signature)
	if err == nil {
		if result.UserID != req.PeerUserID || result.DeviceID != req.PeerDeviceID || !expires.After(now) {
			return E2EEClaimedPackage{}, ErrE2EEConflict
		}
		result.ExpiresAt = expires.Unix()
		return result, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	var recent, recentPair int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE user_id=$2 AND device_id=$3)
		FROM e2ee_key_packages WHERE claimant_user_id=$1 AND claimed_at>$4::timestamptz-interval '10 minutes'`, account.UserID, req.PeerUserID, req.PeerDeviceID, now).
		Scan(&recent, &recentPair); err != nil {
		return result, err
	}
	if recent >= 16 || recentPair >= 2 {
		return result, ErrE2EECapacity
	}
	err = tx.QueryRow(ctx, `UPDATE e2ee_key_packages SET claimant_user_id=$3, claimant_device_id=$4, claim_id=$5, claimed_at=$6
		WHERE package_hash=(SELECT package_hash FROM e2ee_key_packages
			WHERE user_id=$1 AND device_id=$2 AND claimed_at IS NULL AND expires_at>$6
			ORDER BY expires_at, uploaded_at, package_hash LIMIT 1)
		RETURNING user_id::text, device_id::text, wire_data, expires_at, upload_signature`, req.PeerUserID, req.PeerDeviceID, account.UserID, req.DeviceID, req.RequestID, now).
		Scan(&result.UserID, &result.DeviceID, &result.Package, &expires, &result.Signature)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrE2EEPackageUnavailable
	}
	if err != nil {
		return result, err
	}
	result.ExpiresAt = expires.Unix()
	return result, tx.Commit(ctx)
}

func activeE2EEDeviceKey(ctx context.Context, tx pgx.Tx, userID, deviceID string) ([]byte, error) {
	var key []byte
	err := tx.QueryRow(ctx, `SELECT public_key FROM e2ee_devices WHERE user_id=$1 AND device_id=$2 AND status='active'`, userID, deviceID).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrE2EEForbidden
	}
	return key, err
}

func checkE2EEPeer(ctx context.Context, tx pgx.Tx, userID, peerID string) error {
	active, err := activeUser(ctx, tx, peerID, nil)
	if err != nil {
		return err
	}
	if !active {
		return ErrE2EEForbidden
	}
	// The pilot requires a mutual friendship and honors blocks in either direction.
	var allowed bool
	err = tx.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM friendships WHERE user_id=$1 AND friend_id=$2)
		AND EXISTS (SELECT 1 FROM friendships WHERE user_id=$2 AND friend_id=$1)
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id=$1 AND blocked_id=$2) OR (user_id=$2 AND blocked_id=$1))`, userID, peerID).Scan(&allowed)
	if err == nil && !allowed {
		return ErrE2EEForbidden
	}
	return err
}
