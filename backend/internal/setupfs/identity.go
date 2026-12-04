package setupfs

// Identity identifies an open filesystem object and its current link count.
type Identity struct {
	Object string
	Links  uint64
}
