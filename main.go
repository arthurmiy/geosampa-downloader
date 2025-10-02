package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"os/exec"
)

// ----- tipos e utilitários -----

// Em EPT, hierarchy json é: map["L-X-Y-Z"] = count (int64). count == -1 => olhar arquivo do próprio nó.
type HierMap map[string]int64

var httpClient = &http.Client{}

func die(msg string, a ...any) {
	fmt.Fprintf(os.Stderr, msg+"\n", a...)
	os.Exit(1)
}

func must(err error) {
	if err != nil {
		die("erro: %v", err)
	}
}

// Extrai baseURL e nodeKey de: https://host/.../ept-hierarchy/6-19-43-31.json
func parseHierarchyURL(raw string) (baseURL, nodeKey string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(strings.TrimLeft(u.Path, "/"), "/")
	if len(parts) < 2 || parts[len(parts)-2] != "ept-hierarchy" || !strings.HasSuffix(parts[len(parts)-1], ".json") {
		return "", "", fmt.Errorf("URL não parece ept-hierarchy/*.json: %s", raw)
	}
	file := parts[len(parts)-1]
	nodeKey = strings.TrimSuffix(file, ".json")
	basePath := strings.Join(parts[:len(parts)-2], "/")
	u.Path = "/" + basePath
	if basePath == "" {
		u.Path = "/"
	}
	return strings.TrimRight(u.String(), "/"), nodeKey, nil
}

var keyRe = regexp.MustCompile(`^\d+-\d+-\d+-\d+$`)

type Key struct{ L, X, Y, Z int64 }

func parseKey(s string) (Key, error) {
	if !keyRe.MatchString(s) {
		return Key{}, fmt.Errorf("chave inválida: %s", s)
	}
	var k Key
	_, err := fmt.Sscanf(s, "%d-%d-%d-%d", &k.L, &k.X, &k.Y, &k.Z)
	return k, err
}

func keyString(k Key) string { return fmt.Sprintf("%d-%d-%d-%d", k.L, k.X, k.Y, k.Z) }

func parentKey(k Key) (Key, error) {
	if k.L == 0 {
		return Key{}, errors.New("root não tem pai")
	}
	return Key{L: k.L - 1, X: k.X / 2, Y: k.Y / 2, Z: k.Z / 2}, nil
}

func downloadFile(u, outPath string) error {
	resp, err := httpClient.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s -> %d", u, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	tmp := outPath + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err = io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, outPath)
}

// tenta /ept-hierarchy/<key>.json; se 404, tenta <key>.json.gz
func fetchHierarchy(baseURL, nodeKey string) (HierMap, error) {
	base := strings.TrimRight(baseURL, "/")
	try := func(url string, gz bool) (HierMap, int, error) {
		resp, err := httpClient.Get(url)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode, fmt.Errorf("GET %s -> %d", url, resp.StatusCode)
		}
		var r io.Reader = resp.Body
		if gz {
			gr, err := gzip.NewReader(resp.Body)
			if err != nil {
				return nil, resp.StatusCode, err
			}
			defer gr.Close()
			r = gr
		}
		var m HierMap
		if err := json.NewDecoder(r).Decode(&m); err != nil {
			return nil, resp.StatusCode, err
		}
		return m, resp.StatusCode, nil
	}

	// .json primeiro
	uJSON := fmt.Sprintf("%s/ept-hierarchy/%s.json", base, nodeKey)
	m, code, err := try(uJSON, false)
	if err == nil {
		return m, nil
	}
	// se não for 404, retorne o erro
	if code != http.StatusNotFound {
		return nil, err
	}
	// tenta .json.gz
	uGZ := fmt.Sprintf("%s/ept-hierarchy/%s.json.gz", base, nodeKey)
	m, _, err = try(uGZ, true)
	return m, err
}

func validatePath(nodeKey string) error {
	k, err := parseKey(nodeKey)
	if err != nil {
		return err
	}
	for l := k.L; l > 0; l-- {
		k, err = parentKey(k)
		if err != nil {
			return err
		}
	}
	return nil
}

func ancestorsPath(target string) ([]string, error) {
	k, err := parseKey(target)
	if err != nil {
		return nil, err
	}
	var stack []string
	for {
		stack = append(stack, keyString(k))
		if k.L == 0 {
			break
		}
		k, _ = parentKey(k)
	}
	for i, j := 0, len(stack)-1; i < j; i, j = i+1, j-1 {
		stack[i], stack[j] = stack[j], stack[i]
	}
	return stack, nil
}

// ----- crawler (uma única função cobre maxLevel também) -----
// incKeys: lista de chaves alvo (pode ser nil/vazia)
// includeSubtree: se true, baixa também todos os descendentes das chaves alvo
func crawlEPT(baseURL, startKey, outDir string, workers int, maxLevel int, incKeys []Key, includeSubtree bool) error {
	if workers < 1 {
		workers = 1
	}

	var (
		visitedHierarchy sync.Map // nós de hierarquia já abertos
		downloadedLaz    sync.Map // .laz já baixados
	)

	// ---- pool de downloads (.laz) ----
	jobs := make(chan string, 2048)
	errCh := make(chan error, workers)
	var wgDown sync.WaitGroup

	downloader := func() {
		defer wgDown.Done()
		for entry := range jobs {
			if _, ok := downloadedLaz.Load(entry); ok {
				continue
			}
			lazURL := fmt.Sprintf("%s/ept-data/%s.laz", strings.TrimRight(baseURL, "/"), entry)
			outPath := filepath.Join(outDir, entry+".laz")
			if _, statErr := os.Stat(outPath); statErr == nil {
				downloadedLaz.Store(entry, true)
				continue
			}
			if derr := downloadFile(lazURL, outPath); derr != nil {
				errCh <- fmt.Errorf("baixando %s: %w", entry, derr)
				continue
			}
			downloadedLaz.Store(entry, true)
			fmt.Println("ok:", outPath)
		}
	}

	wgDown.Add(workers)
	for i := 0; i < workers; i++ {
		go downloader()
	}

	// ---- DFS síncrono da hierarquia ----
	stack := []string{startKey}
	for len(stack) > 0 {
		k := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if _, dup := visitedHierarchy.LoadOrStore(k, true); dup {
			continue
		}
		hm, err := fetchHierarchy(baseURL, k)
		if err != nil {
			// encerra downloads e reporta
			close(jobs)
			wgDown.Wait()
			close(errCh)
			var errs []string
			for e := range errCh {
				errs = append(errs, e.Error())
			}
			if len(errs) > 0 {
				return fmt.Errorf("erro ao abrir %s: %v\n+ outros: %s", k, err, strings.Join(errs, "\n"))
			}
			return fmt.Errorf("erro ao abrir %s: %w", k, err)
		}

		for entry, pts := range hm {
			ek, _ := parseKey(entry)
			levelOK := (maxLevel < 0) || (int(ek.L) <= maxLevel)

			// --- FILTRO -only ---
			// se incKeys não estiver vazio, restringe:
			// - descer: apenas se entry é ancestral (ou igual) de algum alvo
			// - baixar: apenas se entry é alvo exato, ou (includeSubtree && entry é descendente de algum alvo)
			//shouldDescend := (pts == -1) && (maxLevel < 0 || int(ek.L) <= maxLevel)
			shouldDescend := false
			shouldDownload := (pts > 0) && levelOK

			if (pts == -1) && (maxLevel < 0 || int(ek.L) <= maxLevel) {
				// patch: descer se ancestral de alvo OU (includeSubtree && descendente de alvo)
				if len(incKeys) == 0 {
					shouldDescend = true
				} else {
					ancestorOfTarget := anyTargetBelowOrEqual(ek, incKeys) // ek é ancestral/igual a algum target
					descendantOfTarget := false
					if includeSubtree {
						for _, t := range incKeys {
							if isAncestorOrEqual(t, ek) { // t é ancestral/igual a ek => ek está na subárvore do target
								descendantOfTarget = true
								break
							}
						}
					}
					shouldDescend = ancestorOfTarget || descendantOfTarget
				}
			}

			if len(incKeys) > 0 {

				// baixar: ou entry == target, ou (subtree && entry descendente de target)
				if shouldDownload {
					exact := isExactTarget(ek, incKeys)
					descOf := false
					if includeSubtree && !exact {
						for _, t := range incKeys {
							if isAncestorOrEqual(t, ek) { // t é ancestral de ek
								descOf = true
								break
							}
						}
					}
					shouldDownload = exact || descOf
				}
			}

			// aplica ações
			if shouldDownload {
				jobs <- entry
			}
			if shouldDescend {
				stack = append(stack, entry)
			}
		}
	}

	close(jobs)
	wgDown.Wait()
	close(errCh)

	var errs []string
	for e := range errCh {
		errs = append(errs, e.Error())
	}
	if len(errs) > 0 {
		return fmt.Errorf("ocorreram erros:\n%s", strings.Join(errs, "\n"))
	}
	return nil
}



// cria um arquivo .lof (lista de arquivos) com todos os .laz (e .las) dentro de outDir
func makeLOF(outDir string) (string, int, error) {
    // escreve dentro da própria pasta de saída para caminhos relativos ficarem curtos
    lofPath := filepath.Join(outDir, "inputs.lof")
    f, err := os.Create(lofPath)
    if err != nil {
        return "", 0, err
    }
    defer f.Close()

    count := 0
    err = filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
        if err != nil {
            return err
        }
        if d.IsDir() {
            return nil
        }
        ext := strings.ToLower(filepath.Ext(p))
        if ext == ".laz" || ext == ".las" {
            rel, _ := filepath.Rel(outDir, p)
            if _, werr := fmt.Fprintln(f, rel); werr != nil {
                return werr
            }
            count++
        }
        return nil
    })
    if err != nil {
        return "", 0, err
    }
    return lofPath, count, nil
}

// executa o lasmerge com -lof
func resolveExe(p string) (string, error) {
    // se já for absoluto, ok
    if filepath.IsAbs(p) {
        return p, nil
    }
    // tenta resolver relativo ao diretório atual do processo
    if abs, err := filepath.Abs(p); err == nil {
        if _, err2 := os.Stat(abs); err2 == nil {
            return abs, nil
        }
    }
    // procura no PATH do sistema
    if lp, err := exec.LookPath(p); err == nil {
        return lp, nil
    }
    return "", fmt.Errorf("não encontrei %q; passe -lasmerge com caminho absoluto ou adicione ao PATH", p)
}

func runLasMerge(lasmergeExe, outDir, mergedPath string) error {
    // cria lista
    lofAbs, n, err := makeLOF(outDir)
    if err != nil {
        return fmt.Errorf("gerando .lof: %w", err)
    }
    if n == 0 {
        return fmt.Errorf("nenhum .las/.laz encontrado em %s", outDir)
    }

    // resolva executável para caminho absoluto
    exeAbs, err := resolveExe(lasmergeExe)
    if err != nil {
        return err
    }

    // use saída absoluta
    mergedAbs, _ := filepath.Abs(mergedPath)

    // como vamos definir cmd.Dir = outDir, use um caminho relativo para o .lof
    lofRel, _ := filepath.Rel(outDir, lofAbs)
    if lofRel == "" {
        lofRel = "inputs.lof"
    }

    args := []string{"-lof", lofRel, "-o", mergedAbs, "-olaz"}

    cmd := exec.Command(exeAbs, args...)
    cmd.Dir = outDir
    cmd.Stdout = os.Stdout
    cmd.Stderr = os.Stderr

    fmt.Printf("mesclando %d arquivos com: %s %v (cwd=%s)\n", n, exeAbs, args, cmd.Dir)
    if err := cmd.Run(); err != nil {
        return fmt.Errorf("lasmerge falhou: %w", err)
    }
    fmt.Println("merge concluído em:", mergedAbs)
    return nil
}



// apaga (a) tiles EPT no formato <L-X-Y-Z>.laz/.las, (b) inputs.lof e (c) *.part
// preserva o arquivo de saída do merge (mergedAbs), mesmo que esteja dentro de outDir
func cleanupIntermediates(outDir, mergedAbs string) (int, error) {
    nodeFileRe := regexp.MustCompile(`^\d+-\d+-\d+-\d+\.(la[sz])$`)
    deleted := 0

    err := filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
        if err != nil {
            return err
        }
        if d.IsDir() {
            return nil
        }
        abs, _ := filepath.Abs(p)
        if abs == mergedAbs {
            return nil
        }

        base := strings.ToLower(filepath.Base(p))
        ext := strings.ToLower(filepath.Ext(p))

        // inputs.lof
        if base == "inputs.lof" {
            if remErr := os.Remove(p); remErr != nil {
                return remErr
            }
            deleted++
            return nil
        }

        // restos temporários
        if strings.HasSuffix(base, ".part") {
            if remErr := os.Remove(p); remErr != nil {
                return remErr
            }
            deleted++
            return nil
        }

        // apenas tiles EPT (<L-X-Y-Z>.laz/.las)
        if nodeFileRe.MatchString(base) && (ext == ".laz" || ext == ".las") {
            if remErr := os.Remove(p); remErr != nil {
                return remErr
            }
            deleted++
        }
        return nil
    })
    return deleted, err
}

// parseia "-only" em []Key, ignorando vazios/espacos
func parseOnlyKeys(s string) ([]Key, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	var keys []Key
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		k, err := parseKey(p)
		if err != nil {
			return nil, fmt.Errorf("chave inválida em -only: %q (%v)", p, err)
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// a é ancestral (ou igual) de b?
// (mesma regra da octree: reduzir b por 2^(b.L-a.L) e comparar)
func isAncestorOrEqual(a, b Key) bool {
	if a.L > b.L {
		return false
	}
	d := b.L - a.L
	fx := b.X >> d
	fy := b.Y >> d
	fz := b.Z >> d
	return a.X == fx && a.Y == fy && a.Z == fz
}

// b é descendente (ou igual) de a?
func isDescendantOrEqual(b, a Key) bool { return isAncestorOrEqual(a, b) }

// algum alvo é descendente (ou igual) de k?
func anyTargetBelowOrEqual(k Key, targets []Key) bool {
	for _, t := range targets {
		if isDescendantOrEqual(t, k) { // t está abaixo/igual a k
			return true
		}
	}
	return false
}

// k corresponde exatamente a algum alvo?
func isExactTarget(k Key, targets []Key) bool {
	for _, t := range targets {
		if k.L == t.L && k.X == t.X && k.Y == t.Y && k.Z == t.Z {
			return true
		}
	}
	return false
}


// ----- main -----

func main() {
	runtime.GOMAXPROCS(runtime.NumCPU())

	rawURL := flag.String("url", "", "URL de um ept-hierarchy/<key>.json (ex.: https://host/ept-hierarchy/6-19-43-31.json)")
	outDir := flag.String("out", "output", "pasta de saída para os .laz")
	workers := flag.Int("workers", 8, "downloads paralelos")
	maxLevel := flag.Int("maxlevel", -1, "nível máximo para descer (-1 = ilimitado)")
	merge := flag.Bool("merge", true, "após baixar, juntar todos os .laz em um único arquivo usando lasmerge")
	lasmergePath := flag.String("lasmerge", "./lasmerge.exe", "caminho para o lasmerge.exe")
	mergedOut := flag.String("merged", "merged.laz", "arquivo de saída do merge (.laz)")
	cleanup := flag.Bool("cleanup", false, "apagar tiles intermediários (.laz/.las) e inputs.lof após o merge")
	only := flag.String("only", "", "lista de chaves L-X-Y-Z separadas por vírgula; baixa apenas essas chaves (e opcionalmente seus descendentes com -onlysubtree)")
	onlySubtree := flag.Bool("onlysubtree", false, "se verdadeiro, baixa também todos os descendentes das chaves em -only")

	flag.Parse()



	baseURL, nodeKey, err := parseHierarchyURL(*rawURL)
	must(err)
	must(validatePath(nodeKey))
	must(os.MkdirAll(*outDir, 0o755))

	if path, err := ancestorsPath(nodeKey); err == nil {
		fmt.Println("caminho:", strings.Join(path, " -> "))
	}

		incKeys, err := parseOnlyKeys(*only)
	must(err)

	// se -only foi informado, filtre para garantir que estão debaixo do startKey
	if len(incKeys) > 0 {
		startK, _ := parseKey(nodeKey)
		var filtered []Key
		for _, k := range incKeys {
			if isDescendantOrEqual(k, startK) {
				filtered = append(filtered, k)
			} else {
				fmt.Printf("aviso: %s não está sob %s — ignorando\n", keyString(k), nodeKey)
			}
		}
		incKeys = filtered
		if len(incKeys) == 0 {
			die("nenhuma chave válida em -only está sob %s", nodeKey)
		}
	}

	if *rawURL == "" {
		die("uso: -url https://host/ept-hierarchy/6-19-43-31.json [-out ./out] [-workers 8] [-maxlevel -1]")
	}

	must(crawlEPT(baseURL, nodeKey, *outDir, *workers, *maxLevel, incKeys, *onlySubtree))
	fmt.Println("download concluído.")

	if *merge {
    if err := runLasMerge(*lasmergePath, *outDir, *mergedOut); err != nil {
        die("erro no merge: %v", err)
    }
    if *cleanup {
        mergedAbs, _ := filepath.Abs(*mergedOut)
        n, err := cleanupIntermediates(*outDir, mergedAbs)
        if err != nil {
            die("merge ok, mas falhou ao limpar intermediários: %v", err)
        }
        fmt.Printf("limpeza concluída: %d arquivos removidos.\n", n)
    }
}
}
