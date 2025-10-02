# Geosampa downloader

Ferramenta em Go para baixar **tiles EPT (Entwine Point Tiles)** a partir de um nó específico da hierarquia (`ept-hierarchy/<L-X-Y-Z>.json`) e, opcionalmente, **mesclar** todos os `.laz` baixados em um arquivo único usando **LAStools (`lasmerge`)**. Também é possível **limpar** os arquivos intermediários após o merge.

## O que é EPT?

- Estrutura de **octree** para nuvens de pontos (Potree)Here vai um **README.md** prontinho pro seu projeto 👇
  (Copie o conteúdo inteiro para um arquivo `README.md` na raiz.)

---

# eptfetch

Ferramenta em Go para baixar **tiles EPT (Entwine Point Tiles)** a partir de um nó específico da hierarquia (`ept-hierarchy/<L-X-Y-Z>.json`) e, opcionalmente, **mesclar** todos os `.laz` baixados em um arquivo único usando **LAStools (`lasmerge`)**. Também é possível **limpar** os arquivos intermediários após o merge.

## O que é EPT?

- Estrutura de **octree** para nuvens de pontos.
- A hierarquia fica em `ept-hierarchy/` (arquivos `.json` ou `.json.gz`).
- Os dados dos nós ficam em `ept-data/<L-X-Y-Z>.laz`.
- Em `ept-hierarchy/*.json`, cada chave `L-X-Y-Z` mapeia para:

  - **`-1`**: existe um **subárvore** em `ept-hierarchy/<L-X-Y-Z>.json(.gz)`
  - **`> 0`**: o nó tem essa **contagem de pontos** e **não** possui arquivo de hierarquia próprio.

## Recursos

- Travessia **DFS síncrona** da hierarquia (estável, sem deadlocks).
- **Download paralelo** de tiles `.laz` (pool de workers).
- Suporte a hierarquia **`.json`** e fallback automático para **`.json.gz`**.
- Opção de **nível máximo** da octree (limita profundidade).
- **Merge opcional** com `lasmerge` + geração de `inputs.lof`.
- **Limpeza opcional** de intermediários (`.laz/.las` em `<L-X-Y-Z>`, `inputs.lof`, `*.part`).

---

## Instalação

Requisitos:

- Go **1.20+**
- (Opcional) **LAStools** instalado e acessível (para `-merge`).

```bash
# criar pasta e módulo
mkdir eptfetch
cd eptfetch
go mod init github.com/seuuser/eptfetch

# criar main.go (cole o código do projeto)
# ...

# build
go build -o eptfetch .
```

> No Windows: `go build -o eptfetch.exe .`

---

## Uso

A ferramenta parte de **um nó específico da hierarquia** (ex.: `.../ept-hierarchy/6-19-43-31.json`) e baixa **todos os descendentes** a partir dele.

```bash
./eptfetch \
  -url https://servidor/caminho/ept-hierarchy/6-19-43-31.json \
  -out ./ept_out \
  -workers 8
```

### Flags

| Flag        | Tipo   |        Default | Descrição                                                                                 |
| ----------- | ------ | -------------: | ----------------------------------------------------------------------------------------- |
| `-url`      | string |              — | **(Obrigatório)** URL para `ept-hierarchy/<L-X-Y-Z>.json` do nó inicial.                  |
| `-out`      | string |       `output` | Pasta de saída para os tiles.                                                             |
| `-workers`  | int    |            `8` | Paralelismo de downloads.                                                                 |
| `-maxlevel` | int    |           `-1` | Nível máximo permitido (−1 = sem limite).                                                 |
| `-merge`    | bool   |        `false` | Mescla todos os `.laz` baixados usando `lasmerge`.                                        |
| `-lasmerge` | string | `lasmerge.exe` | Caminho para o executável `lasmerge` (pode ser absoluto ou no `PATH`).                    |
| `-merged`   | string |   `merged.laz` | Caminho/arquivo de saída do merge.                                                        |
| `-cleanup`  | bool   |        `false` | Remove **tiles intermediários** e `inputs.lof` após merge (preserva o arquivo `-merged`). |

### Exemplos

#### Linux/macOS

```bash
./eptfetch \
  -url https://host/dataset/ept-hierarchy/6-19-43-31.json \
  -out ./ept_out \
  -workers 12 \
  -maxlevel -1 \
  -merge \
  -lasmerge /opt/lastools/bin/lasmerge \
  -merged ./merged.laz \
  -cleanup
```

#### Windows (PowerShell / CMD)

> Se o caminho tiver espaços, **use aspas**.

```bat
eptfetch.exe ^
  -url https://host/dataset/ept-hierarchy/6-19-43-31.json ^
  -out ".\ept_out" ^
  -workers 8 ^
  -merge ^
  -lasmerge "D:\Tools\LAStools\bin\lasmerge.exe" ^
  -merged ".\merged.laz" ^
  -cleanup
```

Saída típica:

```
ok: ept_out\6-19-43-31.laz
ok: ept_out\8-79-175-127.laz
...
mesclando 86 arquivos com: D:\Tools\LAStools\bin\lasmerge.exe [-lof inputs.lof -o D:\...\merged.laz -olaz] (cwd=.\ept_out)
merge concluído em: D:\...\merged.laz
limpeza concluída: 86 arquivos removidos.
```

---

## Como funciona (resumo técnico)

1. **Travessia**: abre `ept-hierarchy/<start>.json(.gz)` e percorre o mapa:

   - `pts == -1` → empilha `entry` para abrir seu **próprio** arquivo em seguida (desce a árvore).
   - `pts > 0` → agenda o **download** de `ept-data/<entry>.laz`. **Não** há arquivo de hierarquia para este nó.

2. **Downloads**: um pool de workers consome uma fila (`jobs`) e salva os tiles `.laz`.
3. (Opcional) **Merge**: cria `inputs.lof` e roda `lasmerge -lof inputs.lof -o <merged> -olaz`.
4. (Opcional) **Cleanup**: remove `<L-X-Y-Z>.laz/.las`, `inputs.lof` e `*.part`, preservando `-merged`.

---

## Dicas & Solução de Problemas

- **`404` em ept-hierarchy/<entry>.json.gz**
  Isso é esperado se você tentar abrir hierarquia para nó com `pts > 0`. O código já evita isso (só desce em `-1`).
- **`fork/exec ...: The system cannot find the file specified`**
  O `lasmerge` não foi encontrado. Passe `-lasmerge` com **caminho absoluto** ou adicione a pasta do LAStools ao **PATH**.
- **Lento?**
  Aumente `-workers` (até saturar o link/disco). Use saída em SSD.
- **Arquivo final gigante**
  Avalie usar **COPC** (PDAL `writers.copc`) em vez de um LAZ monolítico. (Não implementado aqui.)
- **Limitar profundidade**
  Use `-maxlevel` para parar, por exemplo, em `10`. Útil para prévias.

---

## Roadmap (idéias)

- Filtro por **AOI/bbox**.
- Exportar direto para **COPC** (via PDAL, se disponível).
- Reintentos e backoff em erros de rede.
- Checkpoint / retomada de sessões.

---

## Licença

Defina sua licença (ex.: MIT) e adicione um arquivo `LICENSE` se quiser distribuir o binário/código.

---

## Agradecimentos

- **Entwine / EPT** pela estrutura de dados.
- **LAStools** (Rapidlasso) pelo `lasmerge`, usado na mesclagem opcional.
  .

* A hierarquia fica em `ept-hierarchy/` (arquivos `.json` ou `.json.gz`).
* Os dados dos nós ficam em `ept-data/<L-X-Y-Z>.laz`.
* Em `ept-hierarchy/*.json`, cada chave `L-X-Y-Z` mapeia para:

  - **`-1`**: existe um **subárvore** em `ept-hierarchy/<L-X-Y-Z>.json(.gz)`
  - **`> 0`**: o nó tem essa **contagem de pontos** e **não** possui arquivo de hierarquia próprio.

## Recursos

- Travessia **DFS síncrona** da hierarquia (estável, sem deadlocks).
- **Download paralelo** de tiles `.laz` (pool de workers).
- Suporte a hierarquia **`.json`** e fallback automático para **`.json.gz`**.
- Opção de **nível máximo** da octree (limita profundidade).
- **Merge opcional** com `lasmerge` + geração de `inputs.lof`.
- **Limpeza opcional** de intermediários (`.laz/.las` em `<L-X-Y-Z>`, `inputs.lof`, `*.part`).

---

## Instalação

Requisitos:

- Go **1.20+**
- (Opcional) **LAStools** instalado e acessível (para `-merge`).

```bash
# criar pasta e módulo
mkdir eptfetch
cd eptfetch
go mod init github.com/seuuser/eptfetch

# criar main.go (cole o código do projeto)
# ...

# build
go build -o eptfetch .
```

> No Windows: `go build -o eptfetch.exe .`

---

## Uso

A ferramenta parte de **um nó específico da hierarquia** (ex.: `.../ept-hierarchy/6-19-43-31.json`) e baixa **todos os descendentes** a partir dele.

```bash
./eptfetch \
  -url https://servidor/caminho/ept-hierarchy/6-19-43-31.json \
  -out ./ept_out \
  -workers 8
```

### Flags

| Flag        | Tipo   |        Default | Descrição                                                                                 |
| ----------- | ------ | -------------: | ----------------------------------------------------------------------------------------- |
| `-url`      | string |              — | **(Obrigatório)** URL para `ept-hierarchy/<L-X-Y-Z>.json` do nó inicial.                  |
| `-out`      | string |       `output` | Pasta de saída para os tiles.                                                             |
| `-workers`  | int    |            `8` | Paralelismo de downloads.                                                                 |
| `-maxlevel` | int    |           `-1` | Nível máximo permitido (−1 = sem limite).                                                 |
| `-merge`    | bool   |        `false` | Mescla todos os `.laz` baixados usando `lasmerge`.                                        |
| `-lasmerge` | string | `lasmerge.exe` | Caminho para o executável `lasmerge` (pode ser absoluto ou no `PATH`).                    |
| `-merged`   | string |   `merged.laz` | Caminho/arquivo de saída do merge.                                                        |
| `-cleanup`  | bool   |        `false` | Remove **tiles intermediários** e `inputs.lof` após merge (preserva o arquivo `-merged`). |

### Exemplos

#### Linux/macOS

```bash
./eptfetch \
  -url https://host/dataset/ept-hierarchy/6-19-43-31.json \
  -out ./ept_out \
  -workers 12 \
  -maxlevel -1 \
  -merge \
  -lasmerge /opt/lastools/bin/lasmerge \
  -merged ./merged.laz \
  -cleanup
```

#### Windows (PowerShell / CMD)

> Se o caminho tiver espaços, **use aspas**.

```bash
.\eptfetch.exe  -url https://ept-m3dc-pmsp.s3-sa-east-1.amazonaws.com/ept-hierarchy/6-19-43-31.json -out .\ept_out -workers 8 -merge -merged ".\merged.laz" -cleanup
```

Saída típica:

```
ok: ept_out\6-19-43-31.laz
ok: ept_out\8-79-175-127.laz
...
mesclando 86 arquivos com: D:\Tools\LAStools\bin\lasmerge.exe [-lof inputs.lof -o D:\...\merged.laz -olaz] (cwd=.\ept_out)
merge concluído em: D:\...\merged.laz
limpeza concluída: 86 arquivos removidos.
```

---

## Como funciona (resumo técnico)

1. **Travessia**: abre `ept-hierarchy/<start>.json(.gz)` e percorre o mapa:

   - `pts == -1` → empilha `entry` para abrir seu **próprio** arquivo em seguida (desce a árvore).
   - `pts > 0` → agenda o **download** de `ept-data/<entry>.laz`. **Não** há arquivo de hierarquia para este nó.

2. **Downloads**: um pool de workers consome uma fila (`jobs`) e salva os tiles `.laz`.
3. (Opcional) **Merge**: cria `inputs.lof` e roda `lasmerge -lof inputs.lof -o <merged> -olaz`.
4. (Opcional) **Cleanup**: remove `<L-X-Y-Z>.laz/.las`, `inputs.lof` e `*.part`, preservando `-merged`.

---

## Dicas & Solução de Problemas

- **`404` em ept-hierarchy/<entry>.json.gz**
  Isso é esperado se você tentar abrir hierarquia para nó com `pts > 0`. O código já evita isso (só desce em `-1`).
- **`fork/exec ...: The system cannot find the file specified`**
  O `lasmerge` não foi encontrado. Passe `-lasmerge` com **caminho absoluto** ou adicione a pasta do LAStools ao **PATH**.
- **Lento?**
  Aumente `-workers` (até saturar o link/disco). Use saída em SSD.
- **Arquivo final gigante**
  Avalie usar **COPC** (PDAL `writers.copc`) em vez de um LAZ monolítico. (Não implementado aqui.)
- **Limitar profundidade**
  Use `-maxlevel` para parar, por exemplo, em `10`. Útil para prévias.

---

## Roadmap (idéias)

- Filtro por **AOI/bbox**.
- Exportar direto para **COPC** (via PDAL, se disponível).
- Reintentos e backoff em erros de rede.
- Checkpoint / retomada de sessões.

---

## Licença

Defina sua licença (ex.: MIT) e adicione um arquivo `LICENSE` se quiser distribuir o binário/código.

---

## Agradecimentos

- **Entwine / EPT** pela estrutura de dados.
- **LAStools** (Rapidlasso) pelo `lasmerge`, usado na mesclagem opcional.
