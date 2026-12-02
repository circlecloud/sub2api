package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type legacyFireFlyDeclaration struct {
	Name     string
	Kind     string
	Receiver string
}

func TestLegacyFireFlyProductionScannerIncludesInternalPackages(t *testing.T) {
	tempDir := t.TempDir()
	internalDir := filepath.Join(tempDir, "internal")
	serviceDir := filepath.Join(internalDir, "service")
	handlerDir := filepath.Join(internalDir, "handler")

	for _, dir := range []string{serviceDir, handlerDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create temp package dir %s: %v", dir, err)
		}
	}

	files := map[string]string{
		filepath.Join(serviceDir, "service.go"):      "package service\ntype ServiceProductionMarker struct{}\n",
		filepath.Join(handlerDir, "handler.go"):      "package handler\ntype HandlerProductionMarker struct{}\n",
		filepath.Join(handlerDir, "handler_test.go"): "package handler\ntype HandlerTestMarker struct{}\n",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write temp production scanner fixture %s: %v", path, err)
		}
	}

	contents := loadInternalProductionGoFiles(t, serviceDir)
	if _, ok := contents[filepath.Join(serviceDir, "service.go")]; !ok {
		t.Fatalf("expected scanner to include service production file %s", filepath.Join(serviceDir, "service.go"))
	}
	if _, ok := contents[filepath.Join(handlerDir, "handler.go")]; !ok {
		t.Fatalf("expected scanner to include handler production file %s", filepath.Join(handlerDir, "handler.go"))
	}
	if _, ok := contents[filepath.Join(handlerDir, "handler_test.go")]; ok {
		t.Fatalf("expected scanner to exclude test file %s", filepath.Join(handlerDir, "handler_test.go"))
	}
}

func TestOpenAIImagesProductionDeclarationsRemain(t *testing.T) {
	mustKeep := []legacyFireFlyDeclaration{
		{Kind: "const", Name: "OpenAIImageProtocolImages"},
		{Kind: "func", Name: "ToImagesRequest", Receiver: "OpenAIImageTask"},
		{Kind: "const", Name: "openAIImagesGenerationsEndpoint"},
		{Kind: "const", Name: "openAIImagesEditsEndpoint"},
		{Kind: "func", Name: "forwardOpenAIImagesAPIKey", Receiver: "OpenAIGatewayService"},
	}

	declarations := parseProductionDeclarations(t, loadInternalProductionGoFiles(t, "."))
	for _, required := range mustKeep {
		if actual, ok := declarations.find(required); !ok {
			t.Fatalf("OpenAI images production declaration %q should remain; searched production files under %s", required.String(), internalRootForScan(t, "."))
		} else if actual.Path == "" {
			t.Fatalf("OpenAI images production declaration %q resolved without a production file path", required.String())
		}
	}
}

func TestLegacyFireFlyOpenAICompatibleShimIsRemoved(t *testing.T) {
	legacyForbidden := []legacyFireFlyDeclaration{
		{Kind: "declaration", Name: "FireFlyImageRequest"},
		{Kind: "declaration", Name: "FireFlyImageResponse"},
		{Kind: "declaration", Name: "FireFlyImageData"},
		{Kind: "func", Name: "Do", Receiver: "FireFlyImageClient"},
		{Kind: "declaration", Name: "resolveFireFlyImageEndpoint"},
		{Kind: "declaration", Name: "buildFireFlyImageRequest"},
		{Kind: "declaration", Name: "fireFlyImageRequestHasReferences"},
		{Kind: "declaration", Name: "collectFireFlyImageReferenceURLs"},
		{Kind: "declaration", Name: "fireFlyImageArtifactsFromResponse"},
		{Kind: "declaration", Name: "fireFlyReferenceImageFormat"},
	}
	mustKeep := []legacyFireFlyDeclaration{
		{Kind: "type", Name: "FireFlyImageErrorResponse"},
		{Kind: "type", Name: "FireFlyImageError"},
		{Kind: "type", Name: "FireFlyGenerateRequest"},
	}

	contents := loadInternalProductionGoFiles(t, ".")
	declarations := parseProductionDeclarations(t, contents)

	for _, forbidden := range legacyForbidden {
		if actual, ok := declarations.findForbidden(forbidden); ok {
			t.Fatalf("legacy FireFly OpenAI-compatible shim declaration %q still exists as %s in production file %s", forbidden.String(), actual.Declaration.String(), actual.Path)
		}
	}
	for _, required := range mustKeep {
		if actual, ok := declarations.find(required); !ok {
			t.Fatalf("native FireFly/error declaration %q should remain; searched production files under %s", required.String(), internalRootForScan(t, "."))
		} else if actual.Path == "" {
			t.Fatalf("native FireFly/error declaration %q resolved without a production file path", required.String())
		}
	}
}

type legacyFireFlyDeclarationMatch struct {
	Declaration legacyFireFlyDeclaration
	Path        string
}

type legacyFireFlyDeclarations []legacyFireFlyDeclarationMatch

func (d legacyFireFlyDeclarations) find(target legacyFireFlyDeclaration) (legacyFireFlyDeclarationMatch, bool) {
	for _, actual := range d {
		if actual.Declaration == target {
			return actual, true
		}
	}
	return legacyFireFlyDeclarationMatch{}, false
}

func (d legacyFireFlyDeclarations) findForbidden(target legacyFireFlyDeclaration) (legacyFireFlyDeclarationMatch, bool) {
	if target.Kind != "declaration" {
		return d.find(target)
	}
	for _, actual := range d {
		if actual.Declaration.Name == target.Name {
			return actual, true
		}
	}
	return legacyFireFlyDeclarationMatch{}, false
}

func parseProductionDeclarations(t *testing.T, contents map[string]string) legacyFireFlyDeclarations {
	t.Helper()

	var declarations legacyFireFlyDeclarations
	for path, body := range contents {
		fileSet := token.NewFileSet()
		parsed, err := parser.ParseFile(fileSet, path, body, 0)
		if err != nil {
			t.Fatalf("parse production Go file %s: %v", path, err)
		}

		for _, decl := range parsed.Decls {
			switch node := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range node.Specs {
					for _, declaration := range declarationNamesFromSpec(node.Tok, spec) {
						declarations = append(declarations, legacyFireFlyDeclarationMatch{Declaration: declaration, Path: path})
					}
				}
			case *ast.FuncDecl:
				declarations = append(declarations, legacyFireFlyDeclarationMatch{
					Declaration: legacyFireFlyDeclaration{Kind: "func", Name: node.Name.Name, Receiver: receiverBaseType(node.Recv)},
					Path:        path,
				})
			}
		}
	}
	if len(declarations) == 0 {
		t.Fatal("expected production declarations to be scanned")
	}
	return declarations
}

func declarationNamesFromSpec(tok token.Token, spec ast.Spec) []legacyFireFlyDeclaration {
	switch node := spec.(type) {
	case *ast.TypeSpec:
		kind := "type"
		if node.Assign.IsValid() {
			kind = "type alias"
		}
		return []legacyFireFlyDeclaration{{Kind: kind, Name: node.Name.Name}}
	case *ast.ValueSpec:
		kind := strings.ToLower(tok.String())
		declarations := make([]legacyFireFlyDeclaration, 0, len(node.Names))
		for _, name := range node.Names {
			declarations = append(declarations, legacyFireFlyDeclaration{Kind: kind, Name: name.Name})
		}
		return declarations
	default:
		return nil
	}
}

func loadInternalProductionGoFiles(t *testing.T, startDir string) map[string]string {
	t.Helper()

	internalRoot := internalRootForScan(t, startDir)
	contents := make(map[string]string)
	if err := filepath.WalkDir(internalRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		contents[path] = string(body)
		return nil
	}); err != nil {
		t.Fatalf("scan production Go files under %s: %v", internalRoot, err)
	}
	if len(contents) == 0 {
		t.Fatalf("expected production Go files to be scanned under %s", internalRoot)
	}
	return contents
}

func internalRootForScan(t *testing.T, startDir string) string {
	t.Helper()

	absStart, err := filepath.Abs(startDir)
	if err != nil {
		t.Fatalf("resolve scan start path %s: %v", startDir, err)
	}
	info, err := os.Stat(absStart)
	if err != nil {
		t.Fatalf("stat scan start path %s: %v", absStart, err)
	}
	if !info.IsDir() {
		absStart = filepath.Dir(absStart)
	}

	for dir := absStart; ; dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "internal" {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	t.Fatalf("scan start path %s is not inside an internal directory", absStart)
	return ""
}

func receiverBaseType(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	return exprBaseType(recv.List[0].Type)
}

func exprBaseType(expr ast.Expr) string {
	switch node := expr.(type) {
	case *ast.Ident:
		return node.Name
	case *ast.StarExpr:
		return exprBaseType(node.X)
	case *ast.SelectorExpr:
		return node.Sel.Name
	case *ast.IndexExpr:
		return exprBaseType(node.X)
	case *ast.IndexListExpr:
		return exprBaseType(node.X)
	case *ast.ParenExpr:
		return exprBaseType(node.X)
	default:
		return ""
	}
}

func (d legacyFireFlyDeclaration) String() string {
	if d.Receiver != "" {
		return d.Kind + " " + d.Receiver + "." + d.Name
	}
	return d.Kind + " " + d.Name
}
