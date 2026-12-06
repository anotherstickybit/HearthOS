package web

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
)

//go:embed templates/*.html static/*
var embeddedFiles embed.FS

func Templates() (*template.Template, error) {
	functions := template.FuncMap{
		"sub": func(left, right int) int { return left - right },
		"dict": func(values ...any) (map[string]any, error) {
			if len(values)%2 != 0 {
				return nil, fmt.Errorf("dict requires key-value pairs")
			}
			result := make(map[string]any, len(values)/2)
			for index := 0; index < len(values); index += 2 {
				key, ok := values[index].(string)
				if !ok {
					return nil, fmt.Errorf("dict key at position %d is not a string", index)
				}
				result[key] = values[index+1]
			}
			return result, nil
		},
	}
	templates, err := template.New("hearthos").Funcs(functions).ParseFS(embeddedFiles, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse embedded templates: %w", err)
	}
	return templates, nil
}

func StaticFiles() (http.FileSystem, error) {
	staticFiles, err := fs.Sub(embeddedFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("open embedded static files: %w", err)
	}
	return http.FS(staticFiles), nil
}
