package adminui

import "embed"

// TemplatesFS contains html/template templates. Pages pair layout_start/layout_end
// around their content, and block_start/block_body/block_end around each section.
//
//go:embed components.tmpl pages/*.tmpl
var TemplatesFS embed.FS

// needs the standalone tailwindcss v4 cli on PATH, for example
//
//	yay -S tailwindcss-bin
//	nix profile install nixpkgs#tailwindcss_4
//	curl -sLo ~/.local/bin/tailwindcss https://github.com/tailwindlabs/tailwindcss/releases/latest/download/tailwindcss-linux-x64 && chmod +x ~/.local/bin/tailwindcss
//
//go:generate tailwindcss --input style.css --output static/style.css --minify
//go:embed static/*
var StaticFS embed.FS
