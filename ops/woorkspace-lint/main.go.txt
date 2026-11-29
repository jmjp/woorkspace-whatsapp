// Command openapi-check valida, DENTRO do módulo woorkspace, se o OpenAPI do
// gateway e o manifesto gerado passam pelo mesmo lint que o editor usa.
//
// Uso (a partir de woorkspace-backend):
//
//	go run ./tools/openapi-check \
//	  -doc   ../../woorkspace-whatsapp/internal/api/openapi.yaml \
//	  -out   ../../woorkspace-whatsapp/integrations/woorkspace-integration.json \
//	  -manifest ../../woorkspace-whatsapp/integrations/woorkspace-integration.json \
//	  -samples ../../woorkspace-whatsapp/ops/samples.json
//
// É uma ferramenta de verificação, não faz parte da aplicação.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"woorkspace/internal/modules/integrations/domain"
	"woorkspace/internal/modules/integrations/openapi"
)

func main() {
	docPath := flag.String("doc", "", "documento OpenAPI a converter")
	outPath := flag.String("out", "", "onde gravar o manifesto convertido")
	manifestPath := flag.String("manifest", "", "manifesto a validar com o lint do domínio")
	samplesPath := flag.String("samples", "", "JSON {op_id: corpo_de_resposta} para validar o schema output")
	baseURL := flag.String("base", "", "override do servers[0].url")
	flag.Parse()

	if *docPath == "" && *manifestPath == "" {
		fmt.Fprintln(os.Stderr, "informe -doc e/ou -manifest")
		os.Exit(2)
	}
	manifest := []byte(nil)
	if *docPath != "" {
		document, err := os.ReadFile(*docPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ler documento:", err)
			os.Exit(1)
		}
		result, err := openapi.Convert(document, openapi.Options{BaseURL: *baseURL})
		if err != nil {
			fmt.Fprintln(os.Stderr, "converter OpenAPI:", err)
			os.Exit(1)
		}
		fmt.Printf("OpenAPI OK: %d operações, slug=%q, nome=%q\n", result.Operations, result.Slug, result.Name)
		for _, warning := range result.Warnings {
			fmt.Println("aviso:", warning)
		}
		manifest = result.Manifest
	}

	if *outPath != "" && len(manifest) > 0 {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, manifest, "", "  "); err != nil {
			fmt.Fprintln(os.Stderr, "indentar manifesto:", err)
			os.Exit(1)
		}
		pretty.WriteByte('\n')
		if err := os.WriteFile(*outPath, pretty.Bytes(), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "gravar manifesto:", err)
			os.Exit(1)
		}
		fmt.Println("manifesto gravado em", *outPath)
	}

	if *manifestPath != "" {
		raw, err := os.ReadFile(*manifestPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ler manifesto:", err)
			os.Exit(1)
		}
		compiled, err := domain.DecodeManifest(raw)
		if err != nil {
			fmt.Fprintln(os.Stderr, "lint do manifesto falhou:", err)
			os.Exit(1)
		}
		fmt.Printf("manifesto OK: %d operações compiladas\n", len(compiled.Ops))

		if *samplesPath != "" {
			if err := validateSamples(compiled, *samplesPath); err != nil {
				fmt.Fprintln(os.Stderr, "amostras:", err)
				os.Exit(1)
			}
		}
	}
}

// validateSamples confere se cada corpo de resposta de exemplo passa no schema
// output da operação correspondente.
func validateSamples(compiled *domain.Compiled, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var samples map[string]json.RawMessage
	if err := json.Unmarshal(raw, &samples); err != nil {
		return err
	}
	checked := 0
	for _, op := range compiled.Ops {
		body, exists := samples[op.ID]
		if !exists {
			if op.Method != "GET" || op.ID == "get_status" {
				fmt.Printf("amostra ausente para %s (ignorado)\n", op.ID)
			}
			continue
		}
		var decoded any
		if err := json.Unmarshal(body, &decoded); err != nil {
			return fmt.Errorf("%s: amostra não é JSON: %w", op.ID, err)
		}
		if issues := op.Output.Validate(decoded); issues.Has() {
			return fmt.Errorf("%s: resposta não casa com output: %v", op.ID, issues)
		}
		checked++
	}
	fmt.Printf("amostras OK: %d respostas validadas contra o schema output\n", checked)
	return nil
}
