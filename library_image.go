package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	_ "golang.org/x/image/webp"
)

// A library item's picture is a link, kept in metadata.image. Lake fetches
// it when the item is shown and draws it with half blocks: each character
// cell is two pixels, the top one in the foreground color and the bottom one
// in the background color, so it works in any truecolor terminal.

const (
	imageMaxBytes  = 15 << 20
	imageMaxPixels = 60_000_000
	imageThumb     = 96 // fetched pictures are shrunk to fit this many pixels a side
	imageMaxCols   = 30
	imageMaxRows   = 15
)

func (it libraryItem) image() string { return metadataValue[string](it.Metadata, "image") }

// imageLink checks a pasted picture link. An empty one is allowed and clears it.
func imageLink(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("Use an image link that starts with https://")
	}
	return u.String(), nil
}

type libraryImage struct {
	thumb    image.Image // nil while loading or after an error
	err      error
	rendered map[int][]string // by width
}

type libraryImageLoaded struct {
	url   string
	thumb image.Image
	err   error
}

// fetchImage downloads and decodes a picture, then shrinks it.
func (c *client) fetchImage(link string) (image.Image, error) {
	req, err := http.NewRequest(http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/gif;q=0.8,*/*;q=0.5")
	req.Header.Set("User-Agent", "lake-tui/1.0 (personal terminal app)")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned HTTP %d", req.URL.Host, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, imageMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > imageMaxBytes {
		return nil, errors.New("image is larger than 15 MB")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("link isn't a PNG, JPEG, WebP or GIF image")
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width*config.Height > imageMaxPixels {
		return nil, errors.New("image is too large")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := fitBox(b.Dx(), b.Dy(), imageThumb, imageThumb)
	return shrink(img, w, h), nil
}

// fitBox scales w×h to fit within maxW×maxH, keeping its shape.
func fitBox(w, h, maxW, maxH int) (int, int) {
	if w*maxH > h*maxW {
		return maxW, max(1, (h*maxW+w/2)/w)
	}
	return max(1, (w*maxH+h/2)/h), maxH
}

// shrink resizes img to w×h by averaging the source pixels each one covers.
func shrink(img image.Image, w, h int) *image.NRGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := b.Min.Y+y*sh/h, b.Min.Y+max((y+1)*sh/h, y*sh/h+1)
		for x := range w {
			x0, x1 := b.Min.X+x*sw/w, b.Min.X+max((x+1)*sw/w, x*sw/w+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb, pa := img.At(sx, sy).RGBA() // premultiplied
					r, g, bl, a, n = r+uint64(pr), g+uint64(pg), bl+uint64(pb), a+uint64(pa), n+1
				}
			}
			c := color.NRGBA{}
			if a > 0 {
				c = color.NRGBA{uint8(r * 255 / a), uint8(g * 255 / a), uint8(bl * 255 / a), uint8(a / n >> 8)}
			}
			out.SetNRGBA(x, y, c)
		}
	}
	return out
}

// renderImage draws a picture at most width cells wide in half blocks.
func renderImage(img image.Image, width int) []string {
	b := img.Bounds()
	// A cell is about twice as tall as it is wide, so two pixels per cell
	// stacked vertically keep the picture's shape.
	cols, px := fitBox(b.Dx(), b.Dy(), min(width, imageMaxCols), imageMaxRows*2)
	rows := (px + 1) / 2
	small := shrink(img, cols, rows*2)
	hex := func(c color.NRGBA) lipgloss.Color {
		return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B))
	}
	lines := make([]string, rows)
	for y := range rows {
		var line strings.Builder
		for x := range cols {
			top, bottom := small.NRGBAAt(x, 2*y), small.NRGBAAt(x, 2*y+1)
			solidTop, solidBottom := top.A >= 128, bottom.A >= 128
			switch {
			case solidTop && solidBottom:
				line.WriteString(lipgloss.NewStyle().Foreground(hex(top)).Background(hex(bottom)).Render("▀"))
			case solidTop:
				line.WriteString(lipgloss.NewStyle().Foreground(hex(top)).Render("▀"))
			case solidBottom:
				line.WriteString(lipgloss.NewStyle().Foreground(hex(bottom)).Render("▄"))
			default:
				line.WriteByte(' ')
			}
		}
		lines[y] = line.String()
	}
	return lines
}

// imageCmd fetches the pictures on screen the first time they're shown:
// the selected item's, and the one found online that's being previewed.
func (m *libraryModel) imageCmd() tea.Cmd {
	var cmds []tea.Cmd
	if it, ok := m.selected(); ok {
		cmds = append(cmds, m.fetchLink(it.image()))
	}
	if m.found != nil {
		cmds = append(cmds, m.fetchLink(m.found[m.pick].Image))
	}
	return tea.Batch(cmds...)
}

func (m *libraryModel) fetchLink(link string) tea.Cmd {
	if link == "" {
		return nil
	}
	if _, seen := m.images[link]; seen {
		return nil
	}
	if m.images == nil {
		m.images = map[string]*libraryImage{}
	}
	m.images[link] = &libraryImage{}
	api := m.api
	return func() tea.Msg {
		thumb, err := api.fetchImage(link)
		return libraryImageLoaded{link, thumb, err}
	}
}

// imageLines is the picture for the detail pane, or a line saying why there isn't one.
func (m *libraryModel) imageLines(link string, width int) []string {
	state := m.images[link]
	switch {
	case state == nil || (state.thumb == nil && state.err == nil):
		return []string{muted.Render("Loading image…")}
	case state.err != nil:
		return []string{muted.Render(clip("Image unavailable · "+safeText(state.err.Error()), width))}
	}
	if state.rendered == nil {
		state.rendered = map[int][]string{}
	}
	if lines, ok := state.rendered[width]; ok {
		return lines
	}
	lines := renderImage(state.thumb, width)
	state.rendered[width] = lines
	return lines
}
