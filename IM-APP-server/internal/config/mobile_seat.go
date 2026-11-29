package config

import (
	"errors"
	"strings"

	"github.com/google/uuid"
)

// MobileSeatEnabledFor matches the hyphenless business UUID shared with OpenIM.
// A present but invalid value never widens the rollout to all users.
func (c OpenIMConfig) MobileSeatEnabledFor(userID string) bool {
	if !c.MobileSessionTakeover {
		return false
	}
	if !c.MobileSeatScoped && c.MobileSeatUser == "" {
		return c.MobileSeatAllUsers
	}
	if c.MobileSeatAllUsers {
		return false
	}
	id, err := uuid.Parse(userID)
	return err == nil && id != uuid.Nil && strings.ReplaceAll(id.String(), "-", "") == c.MobileSeatUser
}

func (c OpenIMConfig) MobileDeliveryEnabledFor(userID string) bool {
	return c.MobileDeliverySync && c.MobileSeatEnabledFor(userID)
}

func (c Config) ValidateMobileSeat() error {
	im := c.OpenIM
	if im.MobileDeliverySync && !im.MobileSessionTakeover {
		return errors.New("OPENIM_MOBILE_DELIVERY_SYNC requires OPENIM_MOBILE_SESSION_TAKEOVER")
	}
	if !im.MobileSessionTakeover {
		return nil
	}
	if im.MobileSeatScoped || im.MobileSeatUser != "" {
		if im.MobileSeatAllUsers {
			return errors.New("configure either IM_APP_MOBILE_SEAT_USER or IM_APP_MOBILE_SEAT_ALL_USERS, not both")
		}
		id, err := uuid.Parse(im.MobileSeatUser)
		if err != nil || id == uuid.Nil || strings.ReplaceAll(id.String(), "-", "") != im.MobileSeatUser {
			return errors.New("IM_APP_MOBILE_SEAT_USER must be one nonzero lowercase hyphenless business UUID")
		}
	} else if c.AppEnvironment == "oss-production" || !im.MobileSeatAllUsers {
		return errors.New("mobile seat requires an explicit IM_APP_MOBILE_SEAT_USER canary (or IM_APP_MOBILE_SEAT_ALL_USERS=true for isolated testing)")
	}
	return nil
}
