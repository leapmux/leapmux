package servicelaunch

import (
	"bufio"
	"errors"

	"github.com/leapmux/leapmux/internal/strictjson"
)

func readNativeMessage(reader *bufio.Reader, target any) error {
	data, err := reader.ReadSlice('\n')
	defer clear(data)
	if err != nil || reader.Buffered() != 0 {
		return errors.New("invalid or extra native helper message")
	}
	return strictjson.Decode(data, target)
}
