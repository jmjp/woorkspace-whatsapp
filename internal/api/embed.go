package api

import _ "embed"

// dashboardHTML é a página de pareamento e testes manuais. Fica embutida no
// binário para o container não precisar de sistema de arquivos nem CDN.
//
//go:embed webui/index.html
var dashboardHTML []byte

// openAPIDocument é o contrato entregue em /openapi.yaml e importado no módulo
// de integrações do woorkspace.
//
//go:embed openapi.yaml
var openAPIDocument []byte

// OpenAPIDocument devolve o documento OpenAPI embutido (usado pelo main e pela
// rota /openapi.yaml).
func OpenAPIDocument() []byte { return openAPIDocument }
