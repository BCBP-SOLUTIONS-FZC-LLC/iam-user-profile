package postgres

import (
	"fmt"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockScannerRow satisfies the interface required by scanUser.
// It fills all fields with valid values except credJSON which gets an invalid object.
type mockScannerRow struct {
	credJSON []byte
}

func (m *mockScannerRow) Scan(dest ...any) error {
	id := uuid.New()
	tenantID := uuid.New()
	email := "test@example.com"
	now := time.Now()

	for i, d := range dest {
		switch i {
		case 0:
			*d.(*uuid.UUID) = id
		case 1:
			*d.(*uuid.UUID) = tenantID
		case 2:
			*d.(**string) = &email // email
		case 3:
			*d.(**string) = nil // username
		case 4:
			*d.(*string) = "Test User" // display_name
		case 5:
			*d.(*bool) = false // display_name_overridden
		case 6:
			// job_title is nullable per migration 000031 (LLD §8.7 scrub semantics)
			// — scanUser reads it as **string. Historic mocks used *string;
			// updated to match the current column type.
			jt := ""
			*d.(**string) = &jt
		case 7:
			*d.(*bool) = false // job_title_overridden
		case 8:
			*d.(*string) = "UTC" // timezone
		case 9:
			*d.(*string) = "en-US" // locale
		case 10:
			*d.(**string) = nil // phone
		case 11:
			*d.(**string) = nil // signature_key
		case 12:
			*d.(**string) = nil // signature_image_hash
		case 13:
			*d.(**string) = nil // signature_version_id (GAP-01)
		case 14:
			*d.(*domain.UserStatus) = domain.UserStatusActive // status
		case 15:
			*d.(*domain.UserSource) = domain.UserSourceLocal // source
		case 16:
			*d.(*bool) = false // provisional
		case 17:
			*d.(*[]byte) = m.credJSON // credentials (JSONB → []byte)
		case 18:
			*d.(*bool) = false // signature_erasure_pending (LLD v10)
		case 19:
			*d.(**time.Time) = nil // last_idp_sync_at (LLD v10)
		case 20:
			*d.(*int64) = 1 // record_version
		case 21:
			*d.(*time.Time) = now // created_at
		case 22:
			*d.(*time.Time) = now // updated_at
		case 23:
			*d.(**time.Time) = nil // deleted_at
		}
	}
	return nil
}

// TestScanUser_InvalidCredentialsJSON covers the
// `return fmt.Errorf("decoding credentials: %w", err)` branch in scanUser.
// A JSON string like `"not_an_object"` is valid JSON but cannot be unmarshaled
// into map[string]string, triggering the decode error.
func TestScanUser_InvalidCredentialsJSON_ReturnsDecodeError(t *testing.T) {
	// `"not_an_object"` is valid JSON but not a JSON object → Unmarshal into
	// map[string]string returns an error.
	row := &mockScannerRow{credJSON: []byte(`"not_an_object"`)}
	var u domain.User
	err := scanUser(row, &u)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decoding credentials")
}

// TestScanUser_ValidCredentials_Succeeds verifies the happy path where
// credentials is a valid JSON object.
func TestScanUser_ValidCredentials_Succeeds(t *testing.T) {
	row := &mockScannerRow{credJSON: []byte(`{"key":"value"}`)}
	var u domain.User
	err := scanUser(row, &u)
	require.NoError(t, err)
	assert.Equal(t, "value", u.Credentials["key"])
}

// TestScanUser_EmptyCredentials_Succeeds verifies that empty credJSON is handled.
func TestScanUser_EmptyCredentials_Succeeds(t *testing.T) {
	row := &mockScannerRow{credJSON: nil}
	var u domain.User
	err := scanUser(row, &u)
	require.NoError(t, err)
	_ = fmt.Sprintf("credentials: %v", u.Credentials)
}
