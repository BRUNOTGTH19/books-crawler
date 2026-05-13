package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/temoto/robotstxt"
	"golang.org/x/net/html"
)

// Book representa um livro extraído do catálogo.
type Book struct {
	Title  string `json:"title"`
	Price  string `json:"price"`
	Rating string `json:"rating"`
}

// fetchPage realiza a requisição HTTP com retry e backoff para erros transitórios.
func fetchPage(ctx context.Context, url string, client *http.Client) (*html.Node, error) {
	const maxRetries = 3
	baseDelay := 2 * time.Second

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(baseDelay * time.Duration(1<<attempt)):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("criando request: %w", err)
		}

		resp, err := client.Do(req)
		if err != nil {
			log.Printf("erro de rede na tentativa %d para %s: %v", attempt+1, url, err)
			continue
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			log.Printf("erro ao ler corpo na tentativa %d para %s: %v", attempt+1, url, err)
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			log.Printf("status %d na tentativa %d para %s, aguardando retry", resp.StatusCode, attempt+1, url)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("status não esperado %d para %s", resp.StatusCode, url)
		}

		doc, err := html.Parse(strings.NewReader(string(body)))
		if err != nil {
			return nil, fmt.Errorf("parse HTML: %w", err)
		}
		return doc, nil
	}
	return nil, fmt.Errorf("esgotadas as tentativas para %s", url)
}

// parseBooks extrai todos os livros de uma página HTML.
func parseBooks(doc *html.Node) []Book {
	var books []Book
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && hasClass(n, "product_pod") {
			book := extractBook(n)
			books = append(books, book)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return books
}

// extractBook extrai os dados de um livro a partir do nó do pod.
func extractBook(n *html.Node) Book {
	var title, price, rating string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "p":
				if hasClass(n, "star-rating") {
					for _, a := range n.Attr {
						if a.Key == "class" {
							parts := strings.Split(a.Val, " ")
							if len(parts) > 1 {
								rating = parts[1]
							}
						}
					}
				}
				if hasClass(n, "price_color") && n.FirstChild != nil {
					price = n.FirstChild.Data
				}
			case "a":
				for _, a := range n.Attr {
					if a.Key == "title" {
						title = a.Val
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return Book{Title: title, Price: price, Rating: rating}
}

// getNextPage retorna a URL relativa da próxima página ou "" se não houver.
func getNextPage(doc *html.Node) string {
	var next string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		// Busca qualquer elemento que tenha a classe "next", independentemente da tag
		if n.Type == html.ElementNode && hasClass(n, "next") {
			// Percorre os filhos em busca do elemento <a>
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && c.Data == "a" {
					for _, a := range c.Attr {
						if a.Key == "href" {
							next = a.Val
							return
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return next
}

// hasClass verifica se o nó possui uma determinada classe CSS (correspondência exata).
func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
		}
	}
	return false
}

// checkRobots consulta o robots.txt e retorna os dados, além do delay definido.
func checkRobots(ctx context.Context, agent string, client *http.Client) (*robotstxt.RobotsData, time.Duration, error) {
	robotsURL := "http://books.toscrape.com/robots.txt"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, robotsURL, nil)
	if err != nil {
		return nil, 0, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	data, err := robotstxt.FromResponse(resp)
	if err != nil {
		return nil, 0, err
	}

	group := data.FindGroup(agent)
	delay := group.CrawlDelay
	if delay == 0 {
		delay = 2 * time.Second // valor padrão conservador
	}
	return data, delay, nil
}

func crawl() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Captura SIGINT para encerramento gracioso
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		<-sigCh
		log.Println("Sinal de interrupção recebido, encerrando...")
		cancel()
	}()

	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	// Respeita robots.txt
	robotsData, crawlDelay, err := checkRobots(ctx, "BooksCrawler/1.0", client)
	if err != nil {
		log.Printf("Aviso: não foi possível ler robots.txt: %v. Usando delay padrão.", err)
		crawlDelay = 2 * time.Second
	}

	base := "http://books.toscrape.com/catalogue/"
	page := "page-1.html"

	// Arquivo de saída no formato JSON Lines (resiliente a falhas)
	outFile, err := os.Create("books.jsonl")
	if err != nil {
		log.Fatalf("Erro ao criar arquivo de saída: %v", err)
	}
	defer outFile.Close()

	encoder := json.NewEncoder(outFile)

	for page != "" {
		url := base + page
		// Verifica permissão no robots.txt
		allowed := true
		if robotsData != nil {
			allowed = robotsData.TestAgent(url, "BooksCrawler/1.0")
		}
		if !allowed {
			log.Printf("URL bloqueada pelo robots.txt: %s", url)
			break
		}

		log.Printf("Coletando: %s", url)
		doc, err := fetchPage(ctx, url, client)
		if err != nil {
			log.Printf("Erro ao coletar %s: %v. Encerrando.", url, err)
			break
		}

		books := parseBooks(doc)
		for _, b := range books {
			if err := encoder.Encode(b); err != nil {
				log.Printf("Erro ao escrever livro no arquivo: %v", err)
			}
		}
		fmt.Printf("Página %s: %d livros extraídos\n", page, len(books))

		next := getNextPage(doc)
		if next == "" {
			break
		}
		page = next

		// Rate limiting conforme robots.txt (ou padrão)
		select {
		case <-ctx.Done():
			log.Println("Crawl cancelado.")
			return
		case <-time.After(crawlDelay):
		}
	}

	log.Println("Coleta finalizada. Resultados salvos em books.jsonl")
}

func main() {
	crawl()
}
