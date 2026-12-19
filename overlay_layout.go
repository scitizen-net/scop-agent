package main

import (
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

func validPosition(p string) bool {
	switch p {
	case "top-left", "top-center", "top-right", "middle-left", "middle-right", "bottom-left", "bottom-center", "bottom-right":
		return true
	}
	return false
}
func validLayout(l string) bool {
	switch l {
	case "stacked", "row", "tiles":
		return true
	}
	return false
}
func validTheme(t string) bool {
	switch t {
	case "classic", "blue", "red", "gold", "purple", "auto":
		return true
	}
	return false
}

// The class-name prefix (before the first underscore) is the ONLY telemetry
// field used to resolve an automatic overlay theme. The manufacturer field,
// seating state and crew role are not consulted.
func themeFromShipClass(metrics map[string]interface{}) (string, bool) {
	className, ok := metrics["ship_class"].(string)
	if !ok {
		return "", false
	}
	prefix, _, found := strings.Cut(strings.TrimSpace(className), "_")
	if !found {
		return "", false
	}
	switch strings.ToUpper(prefix) {
	case "RSI":
		return "blue", true
	case "ESPR":
		return "red", true
	case "ARGO":
		return "gold", true
	case "GAMA":
		return "purple", true
	case "ANVL", "MISC", "MRAI":
		return "classic", true
	default:
		return "", false
	}
}

// Preserve the last displayed theme when an absent/unknown class cannot resolve
// a new one. Initial Auto uses the last manually selected website theme.
type overlayThemeState struct {
	current    string
	lastConfig string
}

func (s *overlayThemeState) resolve(configured, manualFallback string, metrics map[string]interface{}) string {
	if configured != "auto" {
		s.current, s.lastConfig = configured, configured
		return configured
	}
	if s.lastConfig != "auto" {
		s.current = manualFallback
		if s.current == "" || s.current == "auto" {
			s.current = "classic"
		}
	}
	s.lastConfig = "auto"
	if theme, ok := themeFromShipClass(metrics); ok {
		s.current = theme
	}
	if s.current == "" {
		s.current = "classic"
	}
	return s.current
}

func validTilePoint(t TilePoint) bool {
	return !math.IsNaN(t.X) && !math.IsNaN(t.Y) && !math.IsInf(t.X, 0) && !math.IsInf(t.Y, 0) && t.X >= 0 && t.X <= 100 && t.Y >= 0 && t.Y <= 100
}
func knownMetricKey(c []MetricSpec, key string) bool {
	for _, m := range c {
		if m.Key == key {
			return true
		}
	}
	return false
}

// Only the presence of a real value in the current game frame proves the Ship section exists.
// 'cooling' is deliberately unavailable; it is never evidence of a ship by itself.
func shipTelemetryAvailable(catalog []MetricSpec, values map[string]interface{}) bool {
	for _, spec := range catalog {
		if spec.Group != "ship" || spec.Kind == "unavailable" {
			continue
		}
		if v, ok := values[spec.Key]; ok && v != nil {
			if text, ok := v.(string); !ok || strings.TrimSpace(text) != "" {
				return true
			}
		}
	}
	return false
}
func visibleOverlayRows(settings Settings, metrics map[string]interface{}, online bool) []MetricSpec {
	present := online && shipTelemetryAvailable(settings.Catalog, metrics)
	rows := make([]MetricSpec, 0, len(settings.Catalog))
	for _, item := range settings.Catalog {
		if settings.Overlay[item.Key] && (item.Group != "ship" || present) {
			rows = append(rows, item)
		}
	}
	return rows
}
func overlayCoords(position string, left, top, right, bottom, width, height int) (int, int) {
	// Screen edges (not the Windows work area / taskbar margin).
	x, y := right-width, top
	if strings.HasSuffix(position, "left") {
		x = left
	}
	if strings.HasSuffix(position, "center") {
		x = left + (right-left-width)/2
	}
	if strings.HasPrefix(position, "bottom") {
		y = bottom - height
	}
	if strings.HasPrefix(position, "middle") {
		y = top + (bottom-top-height)/2
	}
	if x < left {
		x = left
	}
	if y < top {
		y = top
	}
	return x, y
}

// Coordinates persist as percentages for compatibility with previous releases.
// Actual card geometry is determined from currently visible labels/values.
const (
	freeTileWidth  = 300 // baseline minimum; actual width grows to avoid clipping
	freeTileHeight = 34
	freeTileGap    = 8
	freeTileStepX  = freeTileWidth + freeTileGap
	freeTileStepY  = freeTileHeight + freeTileGap
)

// Card sizing uses the current rendered values, including their units and
// localized labels. Native Windows passes a GDI font measure; X11 uses its
// fixed-font character width. This remains safe for all layouts, including the
// free-tile mode where the configured position is stored as a percentage.
func overlayCardDimensionsMeasured(rows []MetricSpec, metrics map[string]interface{}, screenWidth int, measure func(string) int, translate func(string) string, title func(MetricSpec) string) (cardWidth, labelEnd int) {
	labelEnd, valueWidth := 78, 142
	shipClass, _ := metrics["ship_class"].(string)
	for _, item := range rows {
		name := item.Short
		if name == "" {
			name = item.Label
		}
		if name == "" {
			name = item.Key
		}
		if title != nil {
			name = title(item)
		}
		labelEnd = max(labelEnd, measure(name+":")+20)
		value, _, _, _ := displayMetricWithShip(item, metrics[item.Key], shipClass)
		if translate != nil {
			value = translate(value)
		}
		valueWidth = max(valueWidth, measure(value)+24)
	}
	cardWidth = min(max(freeTileWidth, labelEnd+valueWidth+12), max(48, screenWidth))
	labelEnd = min(labelEnd, max(38, cardWidth-48))
	return
}
func overlayCardDimensions(rows []MetricSpec, metrics map[string]interface{}, screenWidth, charWidth int, translate func(string) string) (cardWidth, labelEnd int) {
	if charWidth <= 0 {
		charWidth = 10
	}
	measure := func(value string) int { return utf8.RuneCountInString(value) * charWidth }
	return overlayCardDimensionsMeasured(rows, metrics, screenWidth, measure, translate, nil)
}

// Row cards are intentionally measured independently. A shared fixed width
// wastes most of a single-row layout and can fill the entire monitor with an
// apparently solid backdrop. The default and free layouts retain their prior
// shared card sizing, so existing saved free-tile coordinates still work.
type rowCard struct {
	x, y, width, labelEnd int
}

func rowCardSizesMeasured(rows []MetricSpec, metrics map[string]interface{}, screenWidth int, measure func(string) int, translate func(string) string, title func(MetricSpec) string) []rowCard {
	cards := make([]rowCard, 0, len(rows))
	shipClass, _ := metrics["ship_class"].(string)
	for _, item := range rows {
		name := item.Short
		if name == "" {
			name = item.Label
		}
		if name == "" {
			name = item.Key
		}
		if title != nil {
			name = title(item)
		}
		value, _, _, _ := displayMetricWithShip(item, metrics[item.Key], shipClass)
		if translate != nil {
			value = translate(value)
		}
		// Six pixels on the left, eight pixels between the label and the
		// value, and six on the right. Bar gauges get a readable minimum
		// track, whereas plain text only occupies the space it needs.
		labelEnd := measure(name+":") + 14
		valueWidth := measure(value) + 14
		if item.Bar {
			valueWidth = max(valueWidth, 100)
		}
		width := max(48, labelEnd+valueWidth+6)
		width = min(width, max(48, screenWidth))
		labelEnd = min(labelEnd, max(16, width-22))
		cards = append(cards, rowCard{width: width, labelEnd: labelEnd})
	}
	return cards
}

// Pack variable-width cards left to right, wrapping only when necessary.
// The window is sized to the actual rightmost card, not a theoretical grid.
// Returning the same coordinates to drawing and hit-testing avoids differences
// between the displayed card borders and the visible X11 shape.
func rowCardsLayout(cards []rowCard, areaWidth int) (width, height int, placed []rowCard) {
	if len(cards) == 0 {
		return 0, freeTileHeight, nil
	}
	areaWidth = max(48, areaWidth)
	placed = make([]rowCard, len(cards))
	x, y := 0, 0
	for i, card := range cards {
		card.width = min(card.width, areaWidth)
		if x != 0 && x+card.width > areaWidth {
			x, y = 0, y+freeTileStepY
		}
		card.x, card.y = x, y
		placed[i] = card
		width = max(width, x+card.width)
		x += card.width + freeTileGap
	}
	return width, y + freeTileHeight, placed
}

// End cells are candidates in their own right: snapping to the final interior
// multiple used to leave a 30–300px strip along the right/bottom edges.
func snapAxis(pos, extent, size, gap int) int {
	maxStart := max(0, extent-size)
	step := size + gap
	if step <= 0 {
		return 0
	}
	nearest := max(0, min(maxStart, (int(math.Round(float64(pos)/float64(step))))*step))
	if math.Abs(float64(pos-maxStart)) < math.Abs(float64(pos-nearest)) {
		return maxStart
	}
	return nearest
}
func snapTileCoordsSized(x, y, areaWidth, areaHeight, tileWidth int) (int, int) {
	return snapAxis(x, areaWidth, tileWidth, freeTileGap), snapAxis(y, areaHeight, freeTileHeight, freeTileGap)
}
func snapTileCoords(x, y, areaWidth, areaHeight int) (int, int) {
	return snapTileCoordsSized(x, y, areaWidth, areaHeight, freeTileWidth)
}
func freeTileCoordsSized(settings Settings, spec MetricSpec, index, areaWidth, areaHeight, tileWidth int) (int, int) {
	if p, ok := settings.TilePositions[spec.Key]; ok && validTilePoint(p) {
		x, y := screenTileCoords(p, areaWidth, areaHeight, tileWidth, freeTileHeight)
		return snapTileCoordsSized(x, y, areaWidth, areaHeight, tileWidth)
	}
	step := tileWidth + freeTileGap
	columns := max(1, (areaWidth+freeTileGap)/step)
	return snapTileCoordsSized(index%columns*step, index/columns*freeTileStepY, areaWidth, areaHeight, tileWidth)
}
func freeTileCoords(settings Settings, spec MetricSpec, index, areaWidth, areaHeight int) (int, int) {
	return freeTileCoordsSized(settings, spec, index, areaWidth, areaHeight, freeTileWidth)
}
func snappedTilePointSized(x, y, areaWidth, areaHeight, tileWidth int) TilePoint {
	sx, sy := snapTileCoordsSized(x, y, areaWidth, areaHeight, tileWidth)
	return tileCoordsToPercent(sx, sy, areaWidth, areaHeight, tileWidth, freeTileHeight)
}
func snappedTilePoint(x, y, areaWidth, areaHeight int) TilePoint {
	return snappedTilePointSized(x, y, areaWidth, areaHeight, freeTileWidth)
}

// "row" keeps every card one line tall, flowing to another line if the
// monitor cannot accommodate all cards horizontally.
func rowLayout(count, areaWidth, tileWidth int) (width, height, columns int) {
	step := tileWidth + freeTileGap
	columns = max(1, (areaWidth+freeTileGap)/step)
	usedColumns := max(1, min(columns, count))
	width = min(areaWidth, usedColumns*step-freeTileGap)
	height = max(1, (count+columns-1)/columns)*freeTileStepY - freeTileGap
	return
}
func rowTileCoords(index, columns, tileWidth int) (int, int) {
	return (index % max(1, columns)) * (tileWidth + freeTileGap), (index / max(1, columns)) * freeTileStepY
}

func defaultTilePoint(index int) TilePoint {
	return TilePoint{X: float64((index % 4) * 24), Y: float64((index / 4) * 12)}
}
func tilePoint(settings Settings, spec MetricSpec, index int) TilePoint {
	if p, ok := settings.TilePositions[spec.Key]; ok && validTilePoint(p) {
		return p
	}
	return defaultTilePoint(index)
}
func screenTileCoords(point TilePoint, areaWidth, areaHeight, tileWidth, tileHeight int) (int, int) {
	return int(math.Round(point.X / 100 * float64(max(0, areaWidth-tileWidth)))), int(math.Round(point.Y / 100 * float64(max(0, areaHeight-tileHeight))))
}
func tileCoordsToPercent(x, y, areaWidth, areaHeight, tileWidth, tileHeight int) TilePoint {
	mx := max(1, areaWidth-tileWidth)
	my := max(1, areaHeight-tileHeight)
	return TilePoint{X: math.Round(math.Max(0, math.Min(100, float64(x)*100/float64(mx)))*1000) / 1000, Y: math.Round(math.Max(0, math.Min(100, float64(y)*100/float64(my)))*1000) / 1000}
}

type overlayPalette struct{ background, accent, fill, track, text, heading, separator [3]byte }

func paletteFor(theme string) overlayPalette {
	switch theme {
	case "blue":
		return overlayPalette{[3]byte{7, 20, 47}, [3]byte{128, 183, 255}, [3]byte{59, 132, 238}, [3]byte{28, 55, 91}, [3]byte{234, 244, 255}, [3]byte{157, 194, 239}, [3]byte{64, 97, 159}}
	case "red":
		return overlayPalette{[3]byte{44, 13, 22}, [3]byte{255, 139, 144}, [3]byte{235, 76, 96}, [3]byte{85, 39, 50}, [3]byte{255, 240, 240}, [3]byte{232, 171, 180}, [3]byte{144, 73, 83}}
	case "gold":
		return overlayPalette{[3]byte{39, 28, 11}, [3]byte{255, 210, 117}, [3]byte{230, 170, 49}, [3]byte{80, 63, 34}, [3]byte{254, 246, 225}, [3]byte{218, 189, 127}, [3]byte{145, 118, 62}}
	case "purple":
		return overlayPalette{[3]byte{27, 13, 45}, [3]byte{195, 153, 255}, [3]byte{146, 94, 221}, [3]byte{59, 37, 88}, [3]byte{249, 240, 255}, [3]byte{204, 179, 232}, [3]byte{109, 75, 145}}
	default:
		return overlayPalette{[3]byte{6, 24, 37}, [3]byte{101, 202, 210}, [3]byte{45, 214, 192}, [3]byte{38, 73, 82}, [3]byte{224, 249, 248}, [3]byte{117, 172, 189}, [3]byte{53, 109, 121}}
	}
}

// applyOverlayAlpha converts a top-down 32-bit GDI BGRA surface to premultiplied
// alpha for UpdateLayeredWindow. Only the background takes user opacity; all
// labels, progress bars and borders stay fully visible. The magenta canvas
// color marks completely transparent space between row/free tiles.
// pixelRect is a half-open surface area: left/top inclusive, right/bottom exclusive.
type pixelRect struct{ left, top, right, bottom int }

// applyOverlayAlphaRects converts only the given areas of a width x height
// surface. Free tiles are drawn on a zero (fully transparent) canvas, so the
// rest of a full-monitor surface is already final and is not scanned.
// Overlapping areas are merged per row so no pixel is converted twice.
func applyOverlayAlphaRects(pixels []byte, width, height int, rects []pixelRect, background [3]byte, opacity int) {
	if width <= 0 || height <= 0 || len(pixels) < width*height*4 {
		return
	}
	type span struct{ from, to int }
	spans := make([]span, 0, len(rects))
	for y := 0; y < height; y++ {
		spans = spans[:0]
		for _, r := range rects {
			if y < r.top || y >= r.bottom {
				continue
			}
			from, to := max(0, r.left), min(width, r.right)
			if from < to {
				spans = append(spans, span{from, to})
			}
		}
		if len(spans) == 0 {
			continue
		}
		sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
		row := y * width * 4
		current := spans[0]
		for _, next := range append(spans[1:], span{width + 1, width + 1}) {
			if next.from <= current.to {
				current.to = max(current.to, next.to)
				continue
			}
			applyOverlayAlpha(pixels[row+current.from*4:row+current.to*4], background, opacity, true)
			current = next
		}
	}
}

func applyOverlayAlpha(pixels []byte, background [3]byte, opacity int, transparentCanvas bool) {
	opacity = max(0, min(100, opacity))
	alpha := byte((opacity*255 + 50) / 100)
	for i := 0; i+3 < len(pixels); i += 4 {
		b, g, r := pixels[i], pixels[i+1], pixels[i+2]
		if transparentCanvas && r == 255 && g == 0 && b == 255 {
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = 0, 0, 0, 0
		} else if r == background[0] && g == background[1] && b == background[2] {
			pixels[i] = byte((int(b)*int(alpha) + 127) / 255)
			pixels[i+1] = byte((int(g)*int(alpha) + 127) / 255)
			pixels[i+2] = byte((int(r)*int(alpha) + 127) / 255)
			pixels[i+3] = alpha
		} else {
			pixels[i+3] = 255
		}
	}
}
