package event

import (
	"github.com/stretchr/testify/assert"
	"testing"
)

func TestGetEventFromMsg(t *testing.T) {
	envelope, err := GetEventFromMsg([]byte(""))
	assert.Error(t, err)
	assert.Nil(t, envelope)

	envelope, err = GetEventFromMsg([]byte("{}"))
	assert.NoError(t, err)
	assert.NotNil(t, envelope)
	assert.Equal(t, "", envelope.Type)
	assert.Equal(t, "", envelope.MessageId)

	envelope, err = GetEventFromMsg([]byte(`{"type":"user-has-joined-capability","messageId":"event-123"}`))
	assert.NoError(t, err)
	assert.NotNil(t, envelope)
	assert.Equal(t, "user-has-joined-capability", envelope.Type)
	assert.Equal(t, "event-123", envelope.MessageId)
}
