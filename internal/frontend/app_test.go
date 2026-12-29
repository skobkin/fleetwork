package frontend

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// The files of the installable app are kept in the web sources; only a build
// copies them into dist.
const public = "../../web/public/"

// The page background of the dark theme.
var background = color.NRGBA{R: 0x13, G: 0x17, B: 0x1d, A: 0xff}

func TestInstallableFilesAreServed(t *testing.T) {
	files := fstest.MapFS{"index.html": {Data: []byte("Fleetwork")}}
	types := map[string]string{
		"manifest.webmanifest":  "application/manifest+json",
		"favicon.svg":           "image/svg+xml",
		"icon-192.png":          "image/png",
		"icon-512.png":          "image/png",
		"icon-maskable-512.png": "image/png",
		"apple-touch-icon.png":  "image/png",
	}
	for name := range types {
		files[name] = &fstest.MapFile{Data: []byte("x")}
	}
	h := handler(files, "1.2.3")
	for name, contentType := range types {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+name, nil))
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != contentType ||
			w.Header().Get("Cache-Control") != "no-cache" || w.Body.String() != "x" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
}

type icon struct {
	Src, Sizes, Type, Purpose string
}

func picture(t *testing.T, name string) image.Image {
	t.Helper()
	f, err := os.Open(public + name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return img
}

func TestManifest(t *testing.T) {
	data, err := os.ReadFile(public + "manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID, Name, Description, Scope, Display string
		ShortName                             string `json:"short_name"`
		StartURL                              string `json:"start_url"`
		BackgroundColor                       string `json:"background_color"`
		ThemeColor                            string `json:"theme_color"`
		Icons                                 []icon
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for field, c := range map[string]struct{ got, want string }{
		"id": {m.ID, "/"}, "name": {m.Name, "Fleetwork"}, "short_name": {m.ShortName, "Fleetwork"},
		"start_url": {m.StartURL, "/"}, "scope": {m.Scope, "/"}, "display": {m.Display, "standalone"},
		"background_color": {m.BackgroundColor, "#13171d"}, "theme_color": {m.ThemeColor, "#13171d"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", field, c.got, c.want)
		}
	}
	if m.Description == "" {
		t.Error("no description")
	}
	want := []icon{
		{"/icon-192.png", "192x192", "image/png", "any"},
		{"/icon-512.png", "512x512", "image/png", "any"},
		{"/icon-maskable-512.png", "512x512", "image/png", "maskable"},
	}
	if len(m.Icons) != len(want) {
		t.Fatalf("icons %+v", m.Icons)
	}
	for i, got := range m.Icons {
		if got != want[i] {
			t.Errorf("icon %+v, want %+v", got, want[i])

			continue
		}
		size := picture(t, strings.TrimPrefix(got.Src, "/")).Bounds().Size()
		if s := got.Sizes; s != strings.Join([]string{itoa(size.X), itoa(size.Y)}, "x") {
			t.Errorf("%s is %v", got.Src, size)
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)

	return string(b)
}

// The system cuts its own shape out of these two, so they are opaque to the
// edges; of the maskable one it may keep only the central circle.
func TestFullBleedIcons(t *testing.T) {
	for _, c := range []struct {
		name string
		size int
		safe float64 // radius of the circle that holds the mark, of the size
	}{{"apple-touch-icon.png", 180, 1}, {"icon-maskable-512.png", 512, 0.4}} {
		img := picture(t, c.name)
		if size := img.Bounds().Size(); size.X != c.size || size.Y != c.size {
			t.Errorf("%s is %v", c.name, size)

			continue
		}
		middle := float64(c.size) / 2
		mark, outside, clear := 0, 0, 0
		for y := range c.size {
			for x := range c.size {
				p, _ := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				if p.A != 0xff {
					clear++
				}
				// Palette images are a shade off here and there.
				if near(p.R, background.R) && near(p.G, background.G) && near(p.B, background.B) {
					continue
				}
				mark++
				if math.Hypot(float64(x)+0.5-middle, float64(y)+0.5-middle) > c.safe*float64(c.size) {
					outside++
				}
			}
		}
		if clear > 0 || outside > 0 || mark == 0 {
			t.Errorf("%s: %d transparent pixels, %d of %d of the mark outside", c.name, clear, outside, mark)
		}
	}
}

func near(a, b uint8) bool { return max(a, b)-min(a, b) <= 6 }

// The other icons keep the rounded shape of the favicon.
func TestRoundedIcons(t *testing.T) {
	for _, name := range []string{"icon-192.png", "icon-512.png"} {
		if _, _, _, a := picture(t, name).At(0, 0).RGBA(); a != 0 {
			t.Errorf("%s: the corner is not transparent", name)
		}
	}
}
