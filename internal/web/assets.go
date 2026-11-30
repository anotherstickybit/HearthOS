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

func IndexTemplate() (*template.Template, error) {
	index, err := template.New("index.html").ParseFS(embeddedFiles, "templates/index.html")
	if err != nil {
		return nil, fmt.Errorf("parse embedded index template: %w", err)
	}
	return index, nil
}

func StaticFiles() (http.FileSystem, error) {
	staticFiles, err := fs.Sub(embeddedFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("open embedded static files: %w", err)
	}
	return http.FS(staticFiles), nil
}
