package handlers

import (
	"github.com/stretchr/testify/assert"
	"testing"
)

func TestGetEventWithPayloadFromMsg(t *testing.T) {
	ep, err := GetEventWithPayloadFromMsg[memberJoinedCapability]([]byte(""))
	assert.Error(t, err)
	assert.Nil(t, ep)

	ep, err = GetEventWithPayloadFromMsg[memberJoinedCapability]([]byte("{}"))
	assert.NoError(t, err)
	assert.NotNil(t, ep)

	assert.Equal(t, "", ep.Type)
	assert.Equal(t, "", ep.MessageId)
	assert.Equal(t, "", ep.Payload.CapabilityID)
	assert.Equal(t, "", ep.Payload.MembershipID)
	assert.Equal(t, "", ep.Payload.UserID)

	ep, err = GetEventWithPayloadFromMsg[memberJoinedCapability]([]byte(`{"type":"user-has-joined-capability","messageId":"event-123","data":{"capabilityId":"9999","membershipId":"membership-456","userId":"dummy@dfds.cloud"}}`))
	assert.NoError(t, err)
	assert.NotNil(t, ep)

	assert.Equal(t, "user-has-joined-capability", ep.Type)
	assert.Equal(t, "event-123", ep.MessageId)
	assert.Equal(t, "9999", ep.Payload.CapabilityID)
	assert.Equal(t, "membership-456", ep.Payload.MembershipID)
	assert.Equal(t, "dummy@dfds.cloud", ep.Payload.UserID)
}
