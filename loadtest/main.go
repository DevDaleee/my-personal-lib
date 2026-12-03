// Gerador de carga para os experimentos do artigo (acessos simultâneos).
//
// Uso:
//
//	go run ./loadtest -scenario list -vus 50 -duration 30s
//
// Cada "VU" (usuário virtual) é uma goroutine que repete a mesma requisição
// até o tempo acabar. No fim, imprime vazão (req/s), erros e latências.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

// result guarda o que interessa de uma requisição.
type result struct {
	op      string // operação feita: "list", "progress" ou "stats"
	latency time.Duration
	status  int // 0 quando a requisição nem chegou a ter resposta (timeout, conexão recusada)
}

func main() {
	base := flag.String("base", "http://20.127.31.213", "URL do gateway")
	scenario := flag.String("scenario", "list", "cenário: list (E1), progress (E2), stats (E3) ou mixed (E4)")
	vus := flag.Int("vus", 10, "usuários virtuais (goroutines) simultâneos")
	duration := flag.Duration("duration", 30*time.Second, "tempo de carga")
	timeout := flag.Duration("timeout", 10*time.Second, "tempo máximo de cada requisição")
	nBooks := flag.Int("books", 20, "E2: quantos livros os VUs dividem (1 = todos no mesmo livro)")
	flag.Parse()

	// Um único http.Client para todas as goroutines: ele é seguro para uso
	// concorrente e reaproveita conexões (keep-alive). MaxIdleConnsPerHost
	// sobe do padrão (2) para não abrir conexão nova a cada requisição.
	client := &http.Client{
		Timeout: *timeout,
		Transport: &http.Transport{
			MaxIdleConns:        *vus,
			MaxIdleConnsPerHost: *vus,
		},
	}

	token, bookIDs, err := setup(client, *base, *scenario == "stats")
	if err != nil {
		log.Fatalf("setup: %v", err)
	}

	// As operações. Cada uma devolve o próprio nome e o status HTTP, para o
	// relatório conseguir separar as métricas quando o cenário mistura várias.
	listBooks := func(int) (string, int) {
		status, _ := send(client, http.MethodGet, *base+"/books", token, nil)
		return "list", status
	}
	// O VU i atualiza sempre o livro i % books. Com -books 1, todos disputam
	// a mesma linha, que o books trava com SELECT ... FOR UPDATE.
	books := bookIDs[:max(1, min(*nBooks, len(bookIDs)))]
	updateProgress := func(vu int) (string, int) {
		url := fmt.Sprintf("%s/books/%s/progress", *base, books[vu%len(books)])
		// Página aleatória entre 1 e 299 (nunca 300, para o livro não virar "read").
		status, _ := send(client, http.MethodPatch, url, token, map[string]int{"current_page": 1 + mathrand.IntN(299)})
		return "progress", status
	}
	// Os três endpoints do stats, sorteados com a mesma chance. Esta é a única
	// chamada síncrona que atravessa as nuvens: gateway (Azure) → stats (AWS).
	statsPaths := []string{"/stats/daily?days=7", "/stats/monthly?months=12", "/stats/streak"}
	readStats := func(int) (string, int) {
		status, _ := send(client, http.MethodGet, *base+statsPaths[mathrand.IntN(len(statsPaths))], token, nil)
		return "stats", status
	}

	// A função que cada VU repete, recebendo o número do VU.
	var do func(vu int) (string, int)
	switch *scenario {
	case "list":
		do = listBooks
	case "progress":
		do = updateProgress
	case "stats":
		do = readStats
	case "mixed":
		// Mistura fixa, escolhida (não medida) para imitar o uso do app:
		// 70% abrir a biblioteca, 20% atualizar a página, 10% ver estatísticas.
		do = func(vu int) (string, int) {
			switch r := mathrand.IntN(100); {
			case r < 70:
				return listBooks(vu)
			case r < 90:
				return updateProgress(vu)
			default:
				return readStats(vu)
			}
		}
	default:
		log.Fatalf("cenário desconhecido: %s", *scenario)
	}

	// O contexto "vence" depois de duration: é o sinal para as goroutines pararem.
	ctx, cancel := context.WithTimeout(context.Background(), *duration)
	defer cancel()

	// Cada goroutine escreve só na sua própria fatia (perVU[i]), então não
	// precisa de mutex. wg.Go dispara a goroutine e o wg.Wait espera todas
	// terminarem antes do relatório.
	perVU := make([][]result, *vus)
	var wg sync.WaitGroup
	start := time.Now()
	for i := range *vus {
		wg.Go(func() {
			for ctx.Err() == nil {
				t := time.Now()
				op, status := do(i)
				perVU[i] = append(perVU[i], result{op: op, latency: time.Since(t), status: status})
			}
		})
	}
	wg.Wait()
	elapsed := time.Since(start)

	var all []result
	for _, r := range perVU {
		all = append(all, r...)
	}
	fmt.Printf("cenario=%s vus=%d duracao=%.1fs\n", *scenario, *vus, elapsed.Seconds())
	report("", elapsed, all)
	if *scenario == "mixed" {
		// Uma linha por operação, para ver se uma atrapalha a outra.
		for _, op := range []string{"list", "progress", "stats"} {
			var rs []result
			for _, r := range all {
				if r.op == op {
					rs = append(rs, r)
				}
			}
			report("op="+op+" ", elapsed, rs)
		}
	}

	if *scenario == "progress" || *scenario == "mixed" {
		ok := 0
		for _, r := range all {
			if r.op == "progress" && r.status == http.StatusOK {
				ok++
			}
		}
		waitStats(client, *base, token, ok)
	}
}

// waitStats mede a consistência eventual: depois da carga, consulta o
// /stats/daily até a soma de "updates" (eventos que o stats da AWS gravou)
// alcançar o número de PATCH que deram 200, ou desistir em 2 minutos.
func waitStats(client *http.Client, base, token string, want int) {
	start := time.Now()
	got := 0
	for time.Since(start) < 2*time.Minute {
		var days []struct {
			Updates int `json:"updates"`
		}
		if err := sendDecode(client, http.MethodGet, base+"/stats/daily?days=7", token, nil, &days); err == nil {
			got = 0
			for _, d := range days {
				got += d.Updates
			}
			if got >= want {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Printf("consistencia: patch_200=%d eventos_no_stats=%d atraso_ate_alcancar=%.1fs\n",
		want, got, time.Since(start).Seconds())
}

// setup cria uma conta nova (e-mail único, senha aleatória só em memória),
// faz login e cadastra 20 livros. Devolve o token e os IDs dos livros.
// Com seedProgress, também atualiza a página de cada livro uma vez, para o
// cenário stats não consultar um usuário sem nenhuma leitura.
func setup(client *http.Client, base string, seedProgress bool) (string, []string, error) {
	email := fmt.Sprintf("loadtest-%d@teste.local", time.Now().UnixNano())
	password := randomHex(16)

	body := map[string]string{"name": "Load Test", "email": email, "password": password}
	if status, err := send(client, http.MethodPost, base+"/auth/register", "", body); err != nil || status != http.StatusCreated {
		return "", nil, fmt.Errorf("register: status %d: %w", status, err)
	}

	var login struct {
		Token string `json:"token"`
	}
	if err := sendDecode(client, http.MethodPost, base+"/auth/login", "", map[string]string{"email": email, "password": password}, &login); err != nil {
		return "", nil, fmt.Errorf("login: %w", err)
	}

	var ids []string
	for i := range 20 {
		book := map[string]any{"title": fmt.Sprintf("Livro %d", i+1), "author": "Autor Teste", "total_pages": 300, "owned": true}
		var created struct {
			ID string `json:"id"`
		}
		if err := sendDecode(client, http.MethodPost, base+"/books", login.Token, book, &created); err != nil {
			return "", nil, fmt.Errorf("create book: %w", err)
		}
		ids = append(ids, created.ID)
	}
	if seedProgress {
		for _, id := range ids {
			url := fmt.Sprintf("%s/books/%s/progress", base, id)
			if status, err := send(client, http.MethodPatch, url, login.Token, map[string]int{"current_page": 50}); err != nil || status != http.StatusOK {
				return "", nil, fmt.Errorf("seed progress: status %d: %w", status, err)
			}
		}
	}
	fmt.Fprintf(os.Stderr, "setup ok: %s com 20 livros\n", email)
	return login.Token, ids, nil
}

// send faz a requisição e devolve só o status. O corpo precisa ser lido até
// o fim e fechado: senão a conexão não volta para o pool do keep-alive.
func send(client *http.Client, method, url, token string, body any) (int, error) {
	resp, err := request(client, method, url, token, body)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// sendDecode é como send, mas decodifica a resposta JSON em out.
func sendDecode(client *http.Client, method, url, token string, body, out any) error {
	resp, err := request(client, method, url, token, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func request(client *http.Client, method, url, token string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return client.Do(req)
}

// report imprime vazão, taxa de erro e percentis de latência. O prefix
// ("op=list ", por exemplo) marca as linhas de uma operação só.
func report(prefix string, elapsed time.Duration, all []result) {
	if len(all) == 0 {
		fmt.Println(prefix + "nenhuma requisição concluída")
		return
	}
	errors := 0
	latencies := make([]time.Duration, len(all))
	for i, r := range all {
		latencies[i] = r.latency
		if r.status < 200 || r.status >= 300 {
			errors++
		}
	}
	slices.Sort(latencies)

	// Percentil pelo método "nearest rank": o valor na posição p% da lista ordenada.
	pct := func(p float64) time.Duration {
		idx := int(p/100*float64(len(latencies))+0.5) - 1
		idx = max(0, min(idx, len(latencies)-1))
		return latencies[idx]
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

	fmt.Printf("%srequisicoes=%d req/s=%.1f erros=%d (%.2f%%)\n",
		prefix, len(all), float64(len(all))/elapsed.Seconds(), errors, 100*float64(errors)/float64(len(all)))
	fmt.Printf("%slatencia ms: p50=%.1f p95=%.1f p99=%.1f max=%.1f\n",
		prefix, ms(pct(50)), ms(pct(95)), ms(pct(99)), ms(latencies[len(latencies)-1]))
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
