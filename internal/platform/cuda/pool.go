package cuda

// PoolSize bounds the textures a device keeps registered after their imports close: the two planes of an NV12 or P010 frame for each of the few frames a video presenter holds at once.
const PoolSize = 8

// Key is what a registered texture can be reused for: the CUcontext it is registered in, its format and its size.
type Key struct {
	Context       uintptr
	Format        uint32
	Width, Height uint32
}

// stream identifies the planes of one format a context imports, whose size changes with the video's.
type stream struct {
	context uintptr
	format  uint32
}

type pooled[T any] struct {
	key Key
	tex T
	reg *Registration
}

// Pool keeps textures registered with CUDA after their imports close, so the next import of the same key maps one instead of registering a texture per frame. Release unregisters and deletes one; a pool belongs to one device and its render thread.
type Pool[T any] struct {
	release func(T, *Registration)
	free    []pooled[T] // oldest first
	sizes   map[stream][2]uint32
}

// NewPool returns an empty pool that frees textures with release.
func NewPool[T any](release func(T, *Registration)) *Pool[T] {
	return &Pool[T]{release: release, sizes: map[stream][2]uint32{}}
}

// Take returns a free texture for key, newest first. Free textures of key's context and format at another size are released, as the video changed size.
func (p *Pool[T]) Take(key Key) (T, *Registration, bool) {
	s := stream{key.Context, key.Format}
	p.sizes[s] = [2]uint32{key.Width, key.Height}
	found := -1
	kept := p.free[:0]
	for _, e := range p.free {
		switch {
		case e.key == key:
			kept = append(kept, e)
		case e.key.Context == key.Context && e.key.Format == key.Format:
			p.release(e.tex, e.reg)
		default:
			kept = append(kept, e)
		}
	}
	clear(p.free[len(kept):])
	p.free = kept
	for i := len(p.free) - 1; i >= 0; i-- {
		if p.free[i].key == key {
			found = i
			break
		}
	}
	if found < 0 {
		var zero T
		return zero, nil, false
	}
	e := p.free[found]
	p.free = append(p.free[:found], p.free[found+1:]...)
	return e.tex, e.reg, true
}

// Put keeps a closed import's texture for the next import of key. It releases the texture instead when its stream has since been imported at another size, and the oldest free texture when the pool holds more than PoolSize.
func (p *Pool[T]) Put(key Key, tex T, reg *Registration) {
	if size, ok := p.sizes[stream{key.Context, key.Format}]; ok && size != [2]uint32{key.Width, key.Height} {
		p.release(tex, reg)
		return
	}
	p.free = append(p.free, pooled[T]{key, tex, reg})
	if len(p.free) > PoolSize {
		p.release(p.free[0].tex, p.free[0].reg)
		p.free = p.free[1:]
	}
}

// Clear releases every free texture, as the device closes or is lost.
func (p *Pool[T]) Clear() {
	for _, e := range p.free {
		p.release(e.tex, e.reg)
	}
	p.free = nil
	clear(p.sizes)
}

// Len reports how many free textures the pool holds.
func (p *Pool[T]) Len() int { return len(p.free) }
