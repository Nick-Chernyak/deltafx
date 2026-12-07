package engine

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"deltafx/internal/conversation"
	"deltafx/internal/images"
	"deltafx/internal/providers"
)

const (
	requestImageBytes = 5 << 20 // base64 on the wire
	requestBodyBytes  = 30 << 20
	requestImageCount = 100
)

// A projection may be a checkpoint, excerpt or a standalone vision call.
// Resolve its images against the active session so fork notices always refer
// to blobs owned by the fork. Older journals have no cached dimensions.
type imageCacheKey struct{}
type imageModelKey struct{ provider, model string }
type imageRoute struct {
	native bool
	vision string
}
type imageProjectionCache struct {
	sync.Mutex
	seen    int
	byImage map[*Image]imageBlob
	byData  map[string]imageBlob
	routes  map[imageModelKey]imageRoute
}

func (c *Client) indexSavedImages(cache *imageProjectionCache) {
	if cache.byData == nil {
		cache.byData = make(map[string]imageBlob)
		cache.byImage = make(map[*Image]imageBlob)
	}
	if c.j.cursor == nil {
		return
	}
	for cache.seen < min(len(c.j.Messages), len(c.j.cursor.State.Messages)) {
		i := cache.seen
		m := c.j.Messages[i]
		blobs := c.j.cursor.State.Messages[i].ImageBlobs
		for k, im := range m.Images {
			if k < len(blobs) {
				ref := blobs[k]
				if ref.Width == 0 && len(im.Data) <= requestImageBytes {
					if data, err := base64.StdEncoding.DecodeString(im.Data); err == nil {
						ref.Width, ref.Height, _ = images.Dimensions(data)
					}
				}
				cache.byImage[&m.Images[k]] = ref
				cache.byData[im.Data] = ref
			}
		}
		cache.seen++
	}
}

func (c *Client) projectRequestImages(ctx context.Context, req conversation.Request) (conversation.Request, error) {
	size := estimateRequest(req)
	if size.images == 0 {
		return req, nil
	}
	cache, _ := ctx.Value(imageCacheKey{}).(*imageProjectionCache)
	if cache == nil {
		cache = &imageProjectionCache{}
	}
	cache.Lock()
	defer cache.Unlock()
	if cache.routes == nil {
		cache.routes = make(map[imageModelKey]imageRoute)
	}
	key := imageModelKey{req.Provider, req.Model}
	route, known := cache.routes[key]
	if !known {
		var err error
		route.native, route.vision, err = providers.ImageModels(ctx, req.Provider, req.Model)
		if err != nil {
			return req, err
		}
		cache.routes[key] = route
	}
	c.indexSavedImages(cache)
	dir, _ := sessionDir(c.ID)
	maxSide := 8000
	if size.images > 20 {
		maxSide = 2000
	}
	remaining := requestBodyBytes - size.textBytes
	slots := requestImageCount
	result := slices.Clone(req.Messages)
	// Reserve room for the newest images first. Earlier messages retain their
	// original positions and each withheld image gets a recovery notice.
	for i := len(result) - 1; i >= 0; i-- {
		m := &result[i]
		if len(m.Images) == 0 {
			continue
		}
		reasons := make([]string, len(m.Images))
		withheld := false
		for k := len(m.Images) - 1; k >= 0; k-- {
			im := m.Images[k]
			ref, indexed := cache.byImage[&m.Images[k]]
			if !indexed {
				ref, indexed = cache.byData[im.Data]
			}
			w, h := ref.Width, ref.Height
			if route.native && len(im.Data) <= requestImageBytes && !indexed {
				if raw, err := base64.StdEncoding.DecodeString(im.Data); err == nil {
					w, h, _ = images.Dimensions(raw)
				}
				ref.Width, ref.Height = w, h
				cache.byData[im.Data] = ref
			}
			var reason string
			switch {
			case !route.native:
				reason = "the selected model does not accept image input"
				if route.vision != "" {
					reason += ". Use the vision tool for this attachment"
				}
			case len(im.Data) > requestImageBytes:
				reason = "its encoded size exceeds 5 MiB"
			case w <= 0 || h <= 0:
				reason = "the image dimensions could not be verified"
			case w > maxSide || h > maxSide:
				reason = fmt.Sprintf("its %d × %d pixels exceed %d pixels per side", w, h, maxSide)
			case slots <= 0 || remaining < len(im.Data)+128:
				reason = "the request exceeds the provider's image budget"
				slots = 0
			default:
				slots--
				remaining -= len(im.Data) + 128
				continue
			}
			saved := ""
			if dir != "" && validBlobHash(ref.SHA256) {
				saved = " The original is saved at \"" + filepath.Join(dir, "blobs", ref.SHA256) + "\"."
				if route.native {
					saved += " Use an available image tool to save a smaller PNG or JPEG in the workspace, then read_file the copy."
				}
			} else if route.native {
				saved = " Ask the user for a smaller copy."
			}
			label := im.Name
			if label == "" {
				label = im.MIME
			}
			reasons[k] = fmt.Sprintf("[Image %q not sent: %s.%s]\n", label, reason, saved)
			remaining -= len(reasons[k])
			withheld = true
		}
		if !withheld {
			continue
		}
		var keep []Image
		var note strings.Builder
		for k, im := range m.Images {
			if reasons[k] != "" {
				note.WriteString(reasons[k])
			} else {
				keep = append(keep, im)
			}
		}
		m.Images = keep
		m.Text = note.String() + m.Text
	}
	req.Messages = result
	return req, nil
}
