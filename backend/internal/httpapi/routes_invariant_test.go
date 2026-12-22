package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestBrowserMutatingRoutesRequireCSRFAndAuth enforces the AGENTS.md security
// boundary directly against the Go AST of every non-test file in httpapi:
//   - Every browser-session mutating route under /api/v1/ (POST/PUT/PATCH/DELETE)
//     must wrap both s.sameOrigin(...) and s.require(...), unless explicitly
//     allowlisted as a non-cookie endpoint (Automation API Bearer token,
//     Connector device-code flow, or logout which still enforces sameOrigin).
func TestBrowserMutatingRoutesRequireCSRFAndAuth(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seenMutating := 0

	nonCookiePrefixes := []string{
		"/api/v1/automation/",
		"/api/v1/connectors/",
	}

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
				return true
			}
			pattern := extractRoutePattern(call.Args[0])
			if pattern == "" {
				return true
			}
			handlerText := string(src[fset.Position(call.Args[1].Pos()).Offset:fset.Position(call.Args[1].End()).Offset])

			method, routePath, hasMethod := strings.Cut(pattern, " ")
			if !hasMethod {
				return true
			}
			switch method {
			case "POST", "PUT", "PATCH", "DELETE":
			default:
				return true
			}
			if !strings.HasPrefix(routePath, "/api/v1/") {
				return true
			}
			for _, prefix := range nonCookiePrefixes {
				if strings.HasPrefix(routePath, prefix) {
					return true
				}
			}
			seenMutating++
			if !strings.Contains(handlerText, "sameOrigin(") {
				t.Errorf("%s:%d: mutating browser route %q is missing sameOrigin CSRF protection: %s",
					name, fset.Position(call.Pos()).Line, pattern, handlerText)
			}
			unauthenticatedAllowed := routePath == "/api/v1/auth/logout" || routePath == "/api/v1/auth/login" || routePath == "/api/v1/auth/setup"
			if !unauthenticatedAllowed && !strings.Contains(handlerText, "require(") {
				t.Errorf("%s:%d: mutating browser route %q is missing s.require(...) authentication: %s",
					name, fset.Position(call.Pos()).Line, pattern, handlerText)
			}
			return true
		})
	}
	if seenMutating < 30 {
		t.Fatalf("expected at least 30 mutating /api/v1/ routes, scanned only %d", seenMutating)
	}
}

func extractRoutePattern(expr ast.Expr) string {
	switch v := expr.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			s, err := strconv.Unquote(v.Value)
			if err == nil {
				return s
			}
		}
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			left := extractRoutePattern(v.X)
			if left != "" {
				right := extractRoutePattern(v.Y)
				return left + right
			}
		}
	}
	return ""
}

// TestHTTPHandlersDoNotUseUnboundedContextBackground enforces that HTTP request
// handlers never pass bare context.Background() to DB/object writes without an
// explicit context.WithTimeout / context.WithDeadline wrapper (or detachedWriteContext).
func TestHTTPHandlersDoNotUseUnboundedContextBackground(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	allowedFuncs := map[string]bool{
		"New":                  true,
		"detachedWriteContext": true,
	}

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || allowedFuncs[fn.Name.Name] {
				continue
			}
			// Walk AST with an ancestor stack so every context.Background() call
			// must be a direct argument to context.WithTimeout or context.WithDeadline.
			var stack []ast.Node
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return false
				}
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Background" {
						if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "context" {
							bounded := false
							if len(stack) > 0 {
								if parent, ok := stack[len(stack)-1].(*ast.CallExpr); ok {
									if psel, ok := parent.Fun.(*ast.SelectorExpr); ok {
										if ppkg, ok := psel.X.(*ast.Ident); ok && ppkg.Name == "context" &&
											(psel.Sel.Name == "WithTimeout" || psel.Sel.Name == "WithDeadline") {
											bounded = true
										}
									}
								}
							}
							if !bounded {
								t.Errorf("%s:%d (%s): bare context.Background() must be wrapped in detachedWriteContext or context.WithTimeout",
									name, fset.Position(call.Pos()).Line, fn.Name.Name)
							}
						}
					}
				}
				stack = append(stack, n)
				return true
			})
		}
	}
}
