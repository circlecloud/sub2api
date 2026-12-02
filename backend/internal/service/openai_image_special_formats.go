package service

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	openAIImageSVGMaxBytes       = 1 << 20
	openAIImageSVGMaxNodes       = 5000
	openAIImageSVGMaxDepth       = 32
	openAIImageSVGMaxExpansion   = 20000
	openAIImageSVGMaxRefDepth    = 48
	openAIImageSVGMaxPathBytes   = 256 << 10
	openAIImageSVGMaxNumbers     = 65536
	openAIImageSVGMaxDimension   = 4096
	openAIImageSVGNamespace      = "http://www.w3.org/2000/svg"
	openAIImageSVGXLinkNamespace = "http://www.w3.org/1999/xlink"
)

type openAIImageSVGInfo struct {
	Bytes         []byte
	Width, Height int
}

type openAIImageSVGReference struct {
	id, kind string
}

type openAIImageSVGNode struct {
	tag      string
	attrs    map[string]string
	children []*openAIImageSVGNode
	refs     []openAIImageSVGReference
	edges    []*openAIImageSVGNode
	state    uint8
	cost     int
	height   int
}

type openAIImageSVGBudget struct {
	numbers, pathBytes, pathCommands, attributes, textBytes int
}

var (
	openAIImageSVGNumber     = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`)
	openAIImageSVGID         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,127}$`)
	openAIImageSVGURL        = regexp.MustCompile(`^url\(#([A-Za-z_][A-Za-z0-9_.-]{0,127})\)$`)
	openAIImageSVGHex        = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	openAIImageSVGFont       = regexp.MustCompile(`^[A-Za-z0-9 _,.-]{1,128}$`)
	openAIImageSVGAspect     = regexp.MustCompile(`^(?:none|x(?:Min|Mid|Max)Y(?:Min|Mid|Max)(?:[ \t\r\n]+(?:meet|slice))?)$`)
	openAIImageSVGXML        = regexp.MustCompile(`^version[ \t\r\n]*=[ \t\r\n]*(?:"1\.0"|'1\.0')(?:[ \t\r\n]+encoding[ \t\r\n]*=[ \t\r\n]*(?:"[Uu][Tt][Ff]-8"|'[Uu][Tt][Ff]-8'))?(?:[ \t\r\n]+standalone[ \t\r\n]*=[ \t\r\n]*(?:"(?:yes|no)"|'(?:yes|no)'))?[ \t\r\n]*$`)
	openAIImageSVGColors     = openAIImageSVGSet("aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet brown burlywood cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan darkblue darkcyan darkgoldenrod darkgray darkgreen darkgrey darkkhaki darkmagenta darkolivegreen darkorange darkorchid darkred darksalmon darkseagreen darkslateblue darkslategray darkslategrey darkturquoise darkviolet deeppink deepskyblue dimgray dimgrey dodgerblue firebrick floralwhite forestgreen fuchsia gainsboro ghostwhite gold goldenrod gray green greenyellow grey honeydew hotpink indianred indigo ivory khaki lavender lavenderblush lawngreen lemonchiffon lightblue lightcoral lightcyan lightgoldenrodyellow lightgray lightgreen lightgrey lightpink lightsalmon lightseagreen lightskyblue lightslategray lightslategrey lightsteelblue lightyellow lime limegreen linen magenta maroon mediumaquamarine mediumblue mediumorchid mediumpurple mediumseagreen mediumslateblue mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream mistyrose moccasin navajowhite navy oldlace olive olivedrab orange orangered orchid palegoldenrod palegreen paleturquoise palevioletred papayawhip peachpuff peru pink plum powderblue purple rebeccapurple red rosybrown royalblue saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue slateblue slategray slategrey snow springgreen steelblue tan teal thistle tomato turquoise violet wheat white whitesmoke yellow yellowgreen none transparent currentcolor inherit")
	openAIImageSVGCommon     = openAIImageSVGSet("id fill stroke stroke-width opacity fill-opacity stroke-opacity fill-rule clip-rule stroke-linecap stroke-linejoin stroke-miterlimit stroke-dasharray stroke-dashoffset transform clip-path color")
	openAIImageSVGAttributes = map[string]map[string]bool{
		"svg": openAIImageSVGSet("width height viewBox version preserveAspectRatio"),
		"g":   {}, "defs": {}, "title": {}, "desc": {},
		"path":     openAIImageSVGSet("d pathLength"),
		"rect":     openAIImageSVGSet("x y width height rx ry"),
		"circle":   openAIImageSVGSet("cx cy r"),
		"ellipse":  openAIImageSVGSet("cx cy rx ry"),
		"line":     openAIImageSVGSet("x1 x2 y1 y2"),
		"polyline": openAIImageSVGSet("points"), "polygon": openAIImageSVGSet("points"),
		"text":           openAIImageSVGSet("x y dx dy font-size font-family font-weight text-anchor dominant-baseline"),
		"tspan":          openAIImageSVGSet("x y dx dy font-size font-family font-weight text-anchor dominant-baseline"),
		"use":            openAIImageSVGSet("href x y width height"),
		"symbol":         openAIImageSVGSet("viewBox preserveAspectRatio"),
		"linearGradient": openAIImageSVGSet("x1 x2 y1 y2 gradientUnits gradientTransform spreadMethod href"),
		"radialGradient": openAIImageSVGSet("cx cy r fx fy fr gradientUnits gradientTransform spreadMethod href"),
		"stop":           openAIImageSVGSet("offset stop-color stop-opacity"),
		"clipPath":       openAIImageSVGSet("clipPathUnits"),
	}
	openAIImageSVGNumeric = openAIImageSVGSet("x y x1 x2 y1 y2 cx cy r rx ry fx fy fr dx dy width height opacity fill-opacity stroke-opacity stop-opacity stroke-width stroke-miterlimit stroke-dashoffset font-size pathLength offset")
)

func openAIImageSVGSet(values string) map[string]bool {
	result := make(map[string]bool)
	for _, value := range strings.Fields(values) {
		result[value] = true
	}
	return result
}

func openAIImageSVGTrimSpace(text string) string {
	return strings.Trim(text, " \t\r\n")
}

func openAIImageSVGError(reason string) error {
	return errors.New("SVG validation failed: " + reason)
}

// extractOpenAIImageSVGDocument accepts a document, one entire fenced block,
// or one exact escape wrapper; it never searches prose for an SVG fragment.
func extractOpenAIImageSVGDocument(text string) ([]byte, error) {
	if len(text) == 0 || len(text) > openAIImageSVGMaxBytes {
		return nil, openAIImageSVGError("byte budget exceeded or empty document")
	}
	text = openAIImageSVGTrimSpace(text)
	if strings.HasPrefix(text, "<escape>") {
		if !strings.HasSuffix(text, "</escape>") || strings.Count(text, "<escape>") != 1 || strings.Count(text, "</escape>") != 1 {
			return nil, openAIImageSVGError("expected one complete escape wrapper")
		}
		text = text[len("<escape>") : len(text)-len("</escape>")]
	} else if strings.HasPrefix(text, "```") {
		lineEnd := strings.IndexByte(text, '\n')
		if lineEnd < 0 {
			return nil, openAIImageSVGError("expected one complete code block")
		}
		language := strings.ToLower(openAIImageSVGTrimSpace(text[3:lineEnd]))
		if language != "" && language != "svg" && language != "xml" {
			return nil, openAIImageSVGError("unsupported code block")
		}
		end := strings.LastIndex(text, "\n```")
		if end <= lineEnd || text[end+1:] != "```" {
			return nil, openAIImageSVGError("expected one complete code block")
		}
		text = strings.TrimSuffix(text[lineEnd+1:end], "\r")
		if strings.Contains(text, "```") {
			return nil, openAIImageSVGError("multiple code blocks are not allowed")
		}
	}
	info, err := validateOpenAIImageSVG([]byte(text), "")
	if err != nil {
		return nil, err
	}
	return info.Bytes, nil
}

// validateOpenAIImageSVG validates the complete document without rewriting it.
// All elements must belong to the SVG namespace so attachment bytes also render as SVG.
func validateOpenAIImageSVG(data []byte, requestedSize string) (openAIImageSVGInfo, error) {
	var result openAIImageSVGInfo
	if len(data) == 0 || len(data) > openAIImageSVGMaxBytes || !utf8.Valid(data) {
		return result, openAIImageSVGError("byte budget exceeded or invalid UTF-8")
	}
	payload := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	decoder := xml.NewDecoder(bytes.NewReader(payload))
	decoder.Strict = true
	var root *openAIImageSVGNode
	var stack []*openAIImageSVGNode
	var nodes []*openAIImageSVGNode
	ids := make(map[string]*openAIImageSVGNode)
	budget := &openAIImageSVGBudget{}
	namespace := ""
	closed, firstToken := false, true
	for {
		tokenStart := decoder.InputOffset()
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return result, openAIImageSVGError("malformed XML")
		}
		switch item := token.(type) {
		case xml.Directive:
			return result, openAIImageSVGError("XML directives and entities are not allowed")
		case xml.ProcInst:
			if !firstToken || item.Target != "xml" || !openAIImageSVGXML.Match(item.Inst) {
				return result, openAIImageSVGError("processing instructions are not allowed")
			}
		case xml.StartElement:
			if closed || len(nodes) >= openAIImageSVGMaxNodes || len(stack) >= openAIImageSVGMaxDepth {
				return result, openAIImageSVGError("document, node or depth budget exceeded")
			}
			if root == nil {
				if item.Name.Local != "svg" || item.Name.Space != openAIImageSVGNamespace {
					return result, openAIImageSVGError("SVG root and namespace required")
				}
				namespace = item.Name.Space
			} else if item.Name.Local == "svg" || item.Name.Space != namespace {
				return result, openAIImageSVGError("inconsistent or nested SVG namespace")
			}
			allowed, exists := openAIImageSVGAttributes[item.Name.Local]
			if !exists {
				return result, openAIImageSVGError("unsupported element")
			}
			node := &openAIImageSVGNode{tag: item.Name.Local, attrs: make(map[string]string)}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				if !openAIImageSVGChildAllowed(parent.tag, node.tag) {
					return result, openAIImageSVGError("unsupported element nesting")
				}
				parent.children = append(parent.children, node)
			} else {
				root = node
			}
			seen := make(map[xml.Name]bool)
			if len(item.Attr) > 32 {
				return result, openAIImageSVGError("attribute count exceeded")
			}
			for _, attr := range item.Attr {
				budget.attributes++
				if seen[attr.Name] || budget.attributes > 20000 || len(attr.Value) > openAIImageSVGMaxPathBytes {
					return result, openAIImageSVGError("duplicate attribute or attribute budget exceeded")
				}
				seen[attr.Name] = true
				if attr.Name.Space == "xmlns" || (attr.Name.Space == "" && attr.Name.Local == "xmlns") {
					if !openAIImageSVGNamespaceAllowed(attr) {
						return result, openAIImageSVGError("unsupported namespace declaration")
					}
					continue
				}
				key := attr.Name.Local
				if attr.Name.Space != "" && !(attr.Name.Space == openAIImageSVGXLinkNamespace && key == "href") {
					return result, openAIImageSVGError("namespaced attributes are not allowed")
				}
				if _, duplicate := node.attrs[key]; duplicate || (!allowed[key] && !openAIImageSVGCommon[key]) {
					return result, openAIImageSVGError("unsupported or duplicate attribute")
				}
				node.attrs[key] = attr.Value
				if err := openAIImageSVGValidateAttribute(node, key, attr.Value, budget); err != nil {
					return result, err
				}
				if key == "id" {
					if ids[attr.Value] != nil {
						return result, openAIImageSVGError("duplicate ID")
					}
					ids[attr.Value] = node
				}
			}
			if node.tag == "use" && node.attrs["href"] == "" {
				return result, openAIImageSVGError("use requires a local reference")
			}
			if node.tag == "path" && node.attrs["d"] == "" {
				return result, openAIImageSVGError("path data required")
			}
			nodes = append(nodes, node)
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 {
				return result, openAIImageSVGError("unexpected closing element")
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				closed = true
			}
		case xml.CharData:
			if len(stack) == 0 {
				// Only literal XML whitespace is legal outside the root;
				// decoded entities and CDATA must not disguise extra content.
				if len(bytes.Trim(payload[tokenStart:decoder.InputOffset()], " \t\r\n")) != 0 {
					return result, openAIImageSVGError("text outside SVG document")
				}
				break
			}
			if len(bytes.Trim(item, " \t\r\n")) != 0 {
				node := stack[len(stack)-1]
				if node.tag != "text" && node.tag != "tspan" && node.tag != "title" && node.tag != "desc" {
					return result, openAIImageSVGError("unexpected text content")
				}
				budget.textBytes += len(item)
				if budget.textBytes > 128<<10 {
					return result, openAIImageSVGError("text budget exceeded")
				}
			}
		case xml.Comment:
			// Comments are inert XML and remain byte-for-byte intact.
		default:
			return result, openAIImageSVGError("unsupported XML token")
		}
		firstToken = false
	}
	if root == nil || !closed || len(stack) != 0 {
		return result, openAIImageSVGError("complete SVG document required")
	}
	for _, node := range nodes {
		node.edges = append(node.edges, node.children...)
		for _, ref := range node.refs {
			target := ids[ref.id]
			if target == nil || !openAIImageSVGReferenceAllowed(ref.kind, target.tag) {
				return result, openAIImageSVGError("unknown or incompatible local reference")
			}
			node.edges = append(node.edges, target)
		}
	}
	if err := openAIImageSVGExpansion(root); err != nil {
		return result, err
	}
	if !openAIImageSVGHasVector(root) {
		return result, openAIImageSVGError("vector element required")
	}
	width, height, err := openAIImageSVGDimensions(root.attrs, requestedSize)
	if err != nil {
		return result, err
	}
	return openAIImageSVGInfo{Bytes: data, Width: width, Height: height}, nil
}

func openAIImageSVGNamespaceAllowed(attr xml.Attr) bool {
	if attr.Name.Space == "" {
		return attr.Value == "" || attr.Value == openAIImageSVGNamespace
	}
	if attr.Name.Local == "xml" || attr.Name.Local == "xmlns" || !openAIImageSVGID.MatchString(attr.Name.Local) {
		return false
	}
	return attr.Value == openAIImageSVGNamespace || attr.Value == openAIImageSVGXLinkNamespace
}

func openAIImageSVGChildAllowed(parent, child string) bool {
	if parent == "title" || parent == "desc" || parent == "stop" {
		return false
	}
	if child == "title" || child == "desc" {
		return true
	}
	switch parent {
	case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon", "use":
		return false
	case "text", "tspan":
		return child == "tspan"
	case "linearGradient", "radialGradient":
		return child == "stop"
	}
	return child != "stop" && child != "tspan"
}

func openAIImageSVGValidateAttribute(node *openAIImageSVGNode, key, value string, budget *openAIImageSVGBudget) error {
	bad := func() error { return openAIImageSVGError("invalid attribute value") }
	if key == "id" {
		if !openAIImageSVGID.MatchString(value) {
			return bad()
		}
		return nil
	}
	attributeBytes := len(value)
	value = openAIImageSVGTrimSpace(value)
	if key == "href" {
		if !strings.HasPrefix(value, "#") || !openAIImageSVGID.MatchString(value[1:]) {
			return openAIImageSVGError("only local references are allowed")
		}
		kind := "gradient"
		if node.tag == "use" {
			kind = "use"
		}
		node.refs = append(node.refs, openAIImageSVGReference{value[1:], kind})
		node.attrs[key] = value
		return nil
	}
	if key == "fill" || key == "stroke" || key == "clip-path" || key == "color" || key == "stop-color" {
		if match := openAIImageSVGURL.FindStringSubmatch(value); match != nil {
			if key == "color" || key == "stop-color" {
				return bad()
			}
			kind := "gradient"
			if key == "clip-path" {
				kind = "clip"
			}
			node.refs = append(node.refs, openAIImageSVGReference{match[1], kind})
			return nil
		}
		if key == "clip-path" {
			if value != "none" {
				return bad()
			}
			return nil
		}
		if !openAIImageSVGPaint(value, budget) {
			return bad()
		}
		return nil
	}
	if openAIImageSVGNumeric[key] {
		number, unit, err := openAIImageSVGScalar(value, budget)
		if err != nil {
			return err
		}
		if strings.Contains(key, "opacity") || key == "offset" {
			maximum := 1.0
			if unit == "%" {
				maximum = 100
			}
			if unit == "px" || number < 0 || number > maximum {
				return bad()
			}
		} else if key == "stroke-miterlimit" || key == "pathLength" {
			if unit != "" || number <= 0 || (key == "stroke-miterlimit" && number < 1) {
				return bad()
			}
		} else {
			if (key == "width" || key == "height" || key == "r" || key == "rx" || key == "ry" || key == "fr" || key == "stroke-width" || key == "font-size") && number < 0 {
				return bad()
			}
			if key == "font-size" && (number == 0 || number > openAIImageSVGMaxDimension) {
				return bad()
			}
		}
		return nil
	}
	switch key {
	case "d":
		budget.pathBytes += attributeBytes
		if budget.pathBytes > openAIImageSVGMaxPathBytes {
			return openAIImageSVGError("path byte budget exceeded")
		}
		return openAIImageSVGPath(value, budget)
	case "viewBox", "points", "stroke-dasharray":
		if key == "stroke-dasharray" && value == "none" {
			return nil
		}
		numbers, err := openAIImageSVGNumbers(value, budget)
		if err != nil {
			return err
		}
		if key == "viewBox" && (len(numbers) != 4 || numbers[2] <= 0 || numbers[3] <= 0) {
			return bad()
		}
		if key == "points" && len(numbers)%2 != 0 {
			return bad()
		}
		if key == "stroke-dasharray" {
			positive := false
			for _, number := range numbers {
				if number < 0 {
					return bad()
				}
				positive = positive || number > 0
			}
			if !positive {
				return bad()
			}
		}
		return nil
	case "transform", "gradientTransform":
		return openAIImageSVGTransform(value, budget)
	case "font-family":
		if !openAIImageSVGFont.MatchString(value) {
			return bad()
		}
		return nil
	case "font-weight":
		if value == "normal" || value == "bold" || value == "bolder" || value == "lighter" {
			return nil
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 1000 {
			return bad()
		}
		return nil
	case "preserveAspectRatio":
		if !openAIImageSVGAspect.MatchString(value) {
			return bad()
		}
		return nil
	}
	choices := map[string]string{
		"version": "1.0 1.1 2.0", "fill-rule": "nonzero evenodd", "clip-rule": "nonzero evenodd",
		"stroke-linecap": "butt round square", "stroke-linejoin": "miter round bevel",
		"text-anchor": "start middle end", "dominant-baseline": "auto text-bottom alphabetic ideographic middle central mathematical hanging text-top",
		"gradientUnits": "userSpaceOnUse objectBoundingBox", "clipPathUnits": "userSpaceOnUse objectBoundingBox", "spreadMethod": "pad reflect repeat",
	}
	for _, choice := range strings.Fields(choices[key]) {
		if value == choice {
			return nil
		}
	}
	return bad()
}

func openAIImageSVGScalar(value string, budget *openAIImageSVGBudget) (float64, string, error) {
	match := openAIImageSVGNumber.FindString(value)
	if match == "" {
		return 0, "", openAIImageSVGError("invalid number")
	}
	unit := value[len(match):]
	if unit != "" && unit != "px" && unit != "%" {
		return 0, "", openAIImageSVGError("unsupported numeric unit")
	}
	number, err := openAIImageSVGParseNumber(match, budget)
	return number, unit, err
}

func openAIImageSVGParseNumber(text string, budget *openAIImageSVGBudget) (float64, error) {
	budget.numbers++
	number, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || math.Abs(number) > 1e9 || budget.numbers > openAIImageSVGMaxNumbers {
		return 0, openAIImageSVGError("numeric budget exceeded or invalid number")
	}
	return number, nil
}

func openAIImageSVGNumbers(text string, budget *openAIImageSVGBudget) ([]float64, error) {
	var numbers []float64
	for {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			if len(numbers) == 0 {
				return nil, openAIImageSVGError("numeric list required")
			}
			return numbers, nil
		}
		if text[0] == ',' {
			if len(numbers) == 0 {
				return nil, openAIImageSVGError("invalid numeric separator")
			}
			text = strings.TrimLeft(text[1:], " \t\r\n")
		}
		token := openAIImageSVGNumber.FindString(text)
		if token == "" {
			return nil, openAIImageSVGError("invalid numeric list")
		}
		number, err := openAIImageSVGParseNumber(token, budget)
		if err != nil {
			return nil, err
		}
		numbers = append(numbers, number)
		text = text[len(token):]
	}
}

func openAIImageSVGPaint(value string, budget *openAIImageSVGBudget) bool {
	if openAIImageSVGHex.MatchString(value) || openAIImageSVGColors[strings.ToLower(value)] {
		return true
	}
	if !strings.HasSuffix(value, ")") {
		return false
	}
	start := strings.IndexByte(value, '(')
	if start < 0 {
		return false
	}
	kind := value[:start]
	if kind != "rgb" && kind != "rgba" && kind != "hsl" && kind != "hsla" {
		return false
	}
	parts := strings.Split(value[start+1:len(value)-1], ",")
	wanted := 3
	if kind == "rgba" || kind == "hsla" {
		wanted = 4
	}
	if len(parts) != wanted {
		return false
	}
	for i, part := range parts {
		n, unit, err := openAIImageSVGScalar(openAIImageSVGTrimSpace(part), budget)
		if err != nil || unit == "px" {
			return false
		}
		maximum := 255.0
		if strings.HasPrefix(kind, "hsl") {
			maximum = 360
			if i == 1 || i == 2 {
				if unit != "%" {
					return false
				}
			}
		}
		if i == 3 {
			maximum = 1
		}
		if unit == "%" {
			maximum = 100
		}
		if n < 0 || n > maximum {
			return false
		}
	}
	return true
}

func openAIImageSVGTransform(text string, budget *openAIImageSVGBudget) error {
	count := 0
	for openAIImageSVGTrimSpace(text) != "" {
		text = strings.TrimLeft(text, " \t\r\n")
		if count > 0 && strings.HasPrefix(text, ",") {
			text = strings.TrimLeft(text[1:], " \t\r\n")
		}
		start := strings.IndexByte(text, '(')
		end := strings.IndexByte(text, ')')
		if start < 0 || end <= start || count >= 32 {
			return openAIImageSVGError("invalid transform or transform budget exceeded")
		}
		name := openAIImageSVGTrimSpace(text[:start])
		numbers, err := openAIImageSVGNumbers(text[start+1:end], budget)
		if err != nil {
			return err
		}
		valid := false
		switch name {
		case "matrix":
			valid = len(numbers) == 6
		case "translate", "scale":
			valid = len(numbers) == 1 || len(numbers) == 2
		case "rotate":
			valid = len(numbers) == 1 || len(numbers) == 3
		case "skewX", "skewY":
			valid = len(numbers) == 1
		}
		if !valid {
			return openAIImageSVGError("invalid transform")
		}
		text = text[end+1:]
		count++
	}
	if count == 0 {
		return openAIImageSVGError("empty transform")
	}
	return nil
}

func openAIImageSVGPath(text string, budget *openAIImageSVGBudget) error {
	first := true
	for {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			if first {
				return openAIImageSVGError("empty path")
			}
			return nil
		}
		budget.pathCommands++
		if budget.pathCommands > openAIImageSVGMaxExpansion {
			return openAIImageSVGError("path command budget exceeded")
		}
		command := text[0]
		text = text[1:]
		if first && command != 'M' && command != 'm' {
			return openAIImageSVGError("path must start with moveto")
		}
		first = false
		arity := 0
		switch command {
		case 'M', 'm', 'L', 'l', 'T', 't':
			arity = 2
		case 'H', 'h', 'V', 'v':
			arity = 1
		case 'C', 'c':
			arity = 6
		case 'S', 's', 'Q', 'q':
			arity = 4
		case 'A', 'a':
			arity = 7
		case 'Z', 'z':
			continue
		default:
			return openAIImageSVGError("unsupported path command")
		}
		arguments := 0
		for {
			text = strings.TrimLeft(text, " \t\r\n")
			if text == "" || strings.IndexByte("MmLlHhVvCcSsQqTtAaZz", text[0]) >= 0 {
				break
			}
			if text[0] == ',' {
				if arguments == 0 {
					return openAIImageSVGError("invalid path separator")
				}
				text = strings.TrimLeft(text[1:], " \t\r\n")
			}
			token := openAIImageSVGNumber.FindString(text)
			if token == "" {
				return openAIImageSVGError("invalid path operand")
			}
			number, err := openAIImageSVGParseNumber(token, budget)
			if err != nil {
				return err
			}
			if command == 'A' || command == 'a' {
				position := arguments % arity
				if ((position == 0 || position == 1) && number < 0) || ((position == 3 || position == 4) && token != "0" && token != "1") {
					return openAIImageSVGError("invalid arc operand")
				}
			}
			arguments++
			text = text[len(token):]
		}
		if arguments == 0 || arguments%arity != 0 {
			return openAIImageSVGError("invalid path operand count")
		}
	}
}

func openAIImageSVGReferenceAllowed(kind, target string) bool {
	switch kind {
	case "gradient":
		return target == "linearGradient" || target == "radialGradient"
	case "clip":
		return target == "clipPath"
	case "use":
		return target == "g" || target == "symbol" || target == "use" || target == "text" || target == "path" || target == "rect" || target == "circle" || target == "ellipse" || target == "line" || target == "polyline" || target == "polygon"
	}
	return false
}

// Memoized costs count repeated expansion without actually expanding the graph.
func openAIImageSVGExpansion(node *openAIImageSVGNode) error {
	if node.state == 1 {
		return openAIImageSVGError("local reference cycle")
	}
	if node.state == 2 {
		return nil
	}
	node.state, node.cost, node.height = 1, 1, 1
	for _, edge := range node.edges {
		if err := openAIImageSVGExpansion(edge); err != nil {
			return err
		}
		node.cost += edge.cost
		if edge.height+1 > node.height {
			node.height = edge.height + 1
		}
		if node.cost > openAIImageSVGMaxExpansion || node.height > openAIImageSVGMaxRefDepth {
			return openAIImageSVGError("reference expansion budget exceeded")
		}
	}
	node.state = 2
	return nil
}

// This is a structural vector-content check, not a prediction of rendered pixels.
func openAIImageSVGHasVector(node *openAIImageSVGNode) bool {
	switch node.tag {
	case "defs", "symbol", "clipPath", "linearGradient", "radialGradient", "stop", "title", "desc":
		return false
	case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon", "text", "use":
		return true
	}
	for _, child := range node.children {
		if openAIImageSVGHasVector(child) {
			return true
		}
	}
	return false
}

func openAIImageSVGDimensions(attrs map[string]string, requestedSize string) (int, int, error) {
	budget := &openAIImageSVGBudget{}
	var box []float64
	if value, ok := attrs["viewBox"]; ok {
		var err error
		box, err = openAIImageSVGNumbers(openAIImageSVGTrimSpace(value), budget)
		if err != nil || len(box) != 4 || box[2] <= 0 || box[3] <= 0 {
			return 0, 0, openAIImageSVGError("invalid root viewBox")
		}
	}
	dimensions := [2]float64{}
	for i, name := range []string{"width", "height"} {
		if value, ok := attrs[name]; ok {
			number, unit, err := openAIImageSVGScalar(openAIImageSVGTrimSpace(value), budget)
			if err != nil || unit == "%" {
				return 0, 0, openAIImageSVGError("absolute root dimensions required")
			}
			dimensions[i] = number
		} else if len(box) == 4 {
			dimensions[i] = box[i+2]
		}
		if dimensions[i] <= 0 || dimensions[i] > openAIImageSVGMaxDimension {
			return 0, 0, openAIImageSVGError("root dimension budget exceeded")
		}
	}
	if requestedSize != "" && requestedSize != "auto" {
		parts := strings.Split(requestedSize, "x")
		if len(parts) != 2 {
			return 0, 0, openAIImageSVGError("invalid requested size")
		}
		for i, part := range parts {
			if part == "" || strings.Trim(part, "0123456789") != "" {
				return 0, 0, openAIImageSVGError("invalid requested size")
			}
			number, err := strconv.Atoi(part)
			if err != nil || float64(number) != dimensions[i] {
				return 0, 0, openAIImageSVGError("dimensions do not match requested size")
			}
		}
	}
	return int(math.Ceil(dimensions[0])), int(math.Ceil(dimensions[1])), nil
}
