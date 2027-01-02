package computer

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// maxPointerShapes limits the images that a session keeps. A desktop uses a few shapes,
// and an animated one uses one for each picture.
const maxPointerShapes = 32

// hostPointer is the pointer of the host as the companion last reported it. The
// companion sends an update only for a change, and the image of a shape only once, so
// a viewer that joins later gets both from here.
type hostPointer struct {
	generation uint64
	last       *leapmuxv1.MediaCursorUpdate
	// shapes holds the update that carried the image of each shape, the oldest first.
	shapes []*leapmuxv1.MediaCursorUpdate
}

func (p *hostPointer) keep(generation uint64, update *leapmuxv1.MediaCursorUpdate) {
	if p.generation != generation {
		*p = hostPointer{generation: generation}
	}
	p.last = update
	if len(update.GetRgba()) == 0 || update.GetCursorId() == "" {
		return
	}
	for i, shape := range p.shapes {
		if shape.GetCursorId() == update.GetCursorId() {
			p.shapes[i] = update
			return
		}
	}
	if len(p.shapes) == maxPointerShapes {
		p.shapes = append(p.shapes[:0:0], p.shapes[1:]...)
	}
	p.shapes = append(p.shapes, update)
}

// sendPointer sends an update of the host pointer to a viewer, with the image of its
// shape when the viewer does not have it. It runs under m.mu.
func (w *Watcher) sendPointer(pointer *hostPointer, update *leapmuxv1.MediaCursorUpdate) {
	if id := update.GetCursorId(); id != "" && !w.shapes[id] {
		if shape := pointer.shape(id); shape != nil {
			update = withShape(update, shape)
			if w.shapes == nil {
				w.shapes = make(map[string]bool)
			}
			w.shapes[id] = true
		}
	}
	w.tryEnqueue(&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{
		Media: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Cursor{Cursor: update}},
	}})
}

func (p *hostPointer) shape(id string) *leapmuxv1.MediaCursorUpdate {
	for _, shape := range p.shapes {
		if shape.GetCursorId() == id {
			return shape
		}
	}
	return nil
}

// withShape shares the image between the copies, because nobody changes it.
func withShape(update, shape *leapmuxv1.MediaCursorUpdate) *leapmuxv1.MediaCursorUpdate {
	return &leapmuxv1.MediaCursorUpdate{
		Visible:           update.GetVisible(),
		X:                 update.GetX(),
		Y:                 update.GetY(),
		CursorId:          update.GetCursorId(),
		HotspotX:          shape.GetHotspotX(),
		HotspotY:          shape.GetHotspotY(),
		Width:             shape.GetWidth(),
		Height:            shape.GetHeight(),
		Rgba:              shape.GetRgba(),
		ImageScale:        shape.GetImageScale(),
		SessionGeneration: update.GetSessionGeneration(),
	}
}
