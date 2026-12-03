package message

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadBytes_TooLarge(t *testing.T) {
	prefix, _ := WriteVarint(nil, uint64(MaxMessageSize)+1)

	_, _, err := ReadBytes(prefix)

	assert.ErrorIs(t, err, ErrMessageTooLarge)
}

func TestReadStringArray_TooLarge(t *testing.T) {
	count, _ := WriteVarint(nil, uint64(MaxMessageSize)+1)

	_, _, err := ReadStringArray(count)

	assert.ErrorIs(t, err, ErrMessageTooLarge)
}
