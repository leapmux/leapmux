package testutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReceive_ReturnsTheNextValue(t *testing.T) {
	ch := make(chan int, 2)
	ch <- 7
	ch <- 8

	assert.Equal(t, 7, Receive(t, ch, "the first value"))
	assert.Equal(t, 8, Receive(t, ch, "the second value"))
}

func TestReceive_ReturnsTheZeroValueOfAClosedChannel(t *testing.T) {
	done := make(chan struct{})
	close(done)

	assert.Equal(t, struct{}{}, Receive(t, done, "the end"))
}
