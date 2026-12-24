package cuda

import (
	"slices"
	"testing"
)

// poolLog records the textures a pool releases.
type poolLog struct{ released []int }

func (l *poolLog) pool() *Pool[int] {
	return NewPool(func(tex int, _ *Registration) { l.released = append(l.released, tex) })
}

func TestPoolReusesTexturesOfTheSameKey(t *testing.T) {
	var log poolLog
	p := log.pool()
	luma := Key{Context: 0xc0, Format: 1, Width: 1920, Height: 1080}
	chroma := Key{Context: 0xc0, Format: 2, Width: 960, Height: 540}
	if _, _, ok := p.Take(luma); ok {
		t.Fatal("an empty pool gave a texture")
	}
	p.Take(chroma)
	regY, regUV := &Registration{}, &Registration{}
	p.Put(luma, 1, regY)
	p.Put(chroma, 2, regUV)
	if tex, reg, ok := p.Take(chroma); !ok || tex != 2 || reg != regUV {
		t.Fatalf("Take(chroma) = %d, %p, %v", tex, reg, ok)
	}
	if tex, reg, ok := p.Take(luma); !ok || tex != 1 || reg != regY {
		t.Fatalf("Take(luma) = %d, %p, %v", tex, reg, ok)
	}
	if _, _, ok := p.Take(luma); ok {
		t.Fatal("a texture was handed out twice")
	}
	if len(log.released) != 0 {
		t.Fatalf("released %v while reusing", log.released)
	}
	// Another context's planes of the same format and size are other textures.
	other := luma
	other.Context = 0xc1
	p.Put(luma, 3, &Registration{})
	if _, _, ok := p.Take(other); ok {
		t.Fatal("a texture registered in another context was reused")
	}
}

func TestPoolReleasesOnSizeChange(t *testing.T) {
	var log poolLog
	p := log.pool()
	sd := Key{Context: 0xc0, Format: 1, Width: 1280, Height: 720}
	hd := Key{Context: 0xc0, Format: 1, Width: 1920, Height: 1080}
	chroma := Key{Context: 0xc0, Format: 2, Width: 640, Height: 360}
	p.Take(sd)
	p.Take(chroma)
	p.Put(sd, 1, &Registration{})
	p.Put(sd, 2, &Registration{})
	p.Put(chroma, 3, &Registration{})
	// The video grows: the next import's miss releases the free textures of the old size, not other formats'.
	if _, _, ok := p.Take(hd); ok {
		t.Fatal("a texture of another size was reused")
	}
	if !slices.Equal(log.released, []int{1, 2}) || p.Len() != 1 {
		t.Fatalf("released %v, %d free", log.released, p.Len())
	}
	// A frame of the old size that closes late is released, not kept.
	p.Put(sd, 4, &Registration{})
	if !slices.Equal(log.released, []int{1, 2, 4}) || p.Len() != 1 {
		t.Fatalf("released %v, %d free", log.released, p.Len())
	}
	p.Put(hd, 5, &Registration{})
	if tex, _, ok := p.Take(hd); !ok || tex != 5 {
		t.Fatalf("Take(hd) = %d, %v", tex, ok)
	}
}

func TestPoolEvictsOldestBeyondItsSize(t *testing.T) {
	var log poolLog
	p := log.pool()
	key := Key{Context: 0xc0, Format: 1, Width: 64, Height: 64}
	p.Take(key)
	for tex := range PoolSize + 2 {
		p.Put(key, tex, &Registration{})
	}
	if !slices.Equal(log.released, []int{0, 1}) || p.Len() != PoolSize {
		t.Fatalf("released %v, %d free", log.released, p.Len())
	}
	if tex, _, ok := p.Take(key); !ok || tex != PoolSize+1 {
		t.Fatalf("Take = %d, %v; want the newest", tex, ok)
	}
	p.Clear()
	if p.Len() != 0 || len(log.released) != PoolSize+1 {
		t.Fatalf("after Clear: released %v, %d free", log.released, p.Len())
	}
}
