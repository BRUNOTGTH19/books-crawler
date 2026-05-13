# Análise e Correções do Crawler

## Problemas encontrados no código original

### 1. Variável global `results` sem persistência
**Impacto**: Em caso de falha ou interrupção, todos os dados coletados são perdidos. Além disso, a concorrência futura seria inviável e o estado compartilhado dificulta testes.

**Correção**: Os livros são extraídos página a página e gravados imediatamente em um arquivo no formato **JSON Lines** (`books.jsonl`). Assim, mesmo que o processo caia, os dados já persistidos permanecem seguros.

---

### 2. Ponto de partida incorreto (`page-2.htm`)
**Impacto**: O crawler ignorava completamente a primeira página de resultados, iniciando da segunda. A extensão `.htm` está errada — o site utiliza `.html`.

**Correção**: Início definido para `page-1.html`, que é a real primeira página do catálogo.

---

### 3. Duplicação da extração na última página
**Impacto**: Quando `getNextPage` retornava vazio, o código chamava `parseBooks(doc)` novamente, duplicando os livros da última página no resultado final.

**Correção**: A página atual é analisada apenas uma vez. Se não houver próxima, o laço é encerrado imediatamente.

---

### 4. Cliente HTTP sem timeout e sem retentativas
**Impacto**: Requisições podiam travar indefinidamente. Erros transientes (rede, `429 Too Many Requests`, `5xx`) causavam a parada completa do crawler.

**Correção**:
- Uso de `http.Client` com timeout de 30 segundos.
- Função `fetchPage` com até 3 tentativas e backoff exponencial (2s, 4s, 8s) para tratar erros temporários.

---

### 5. Falta de rate limiting e desrespeito ao `robots.txt`
**Impacto**: A ausência de pausas entre requisições poderia sobrecarregar o servidor ou levar a banimento por excesso de tráfego. Ignorar o `robots.txt` é uma prática antiética e arriscada.

**Correção**:
- Antes de iniciar, o `robots.txt` é lido e respeitado (bloqueios e `Crawl-Delay`).
- Um atraso é aplicado entre cada página, no mínimo o valor sugerido pelo `robots.txt` ou um padrão de 2 segundos.

---

### 6. Verificação frágil de classes CSS (`hasClass`)
**Impacto**: A implementação original usava `strings.Contains`, que podia causar falsos positivos (ex: classe `product_pod` casando com `product_pod_extra`). Isso poderia extrair elementos incorretos.

**Correção**: `hasClass` agora quebra o atributo `class` em campos separados por espaços e faz comparação exata.

---

### 7. Cabeçalho `Accept-Encoding: zstd` desnecessário
**Impacto**: O servidor pode não suportar `zstd`, resultando em respostas não compactadas ou erros. O cliente Go já negocia automaticamente `gzip` e `deflate`.

**Correção**: Remoção do cabeçalho customizado; a compressão padrão é utilizada automaticamente.

---

### 8. Navegação rígida na extração do link "próximo"
**Impacto**: A função `getNextPage` original buscava apenas por elementos `<li>` com a classe `"next"`. Caso o site utilizasse outra tag para a paginação, o crawler não encontraria o link e pararia precocemente.

**Correção**: A busca foi generalizada para localizar **qualquer elemento** com a classe `"next"`, independentemente da tag (pode ser `<li>`, `<span>`, etc.), e então extrair o atributo `href` do primeiro filho `<a>` encontrado. Isso torna a navegação mais robusta a variações de layout.

---

### 9. Tratamento de erros simplista
**Impacto**: Qualquer erro de rede ou parse HTML interrompia todo o processo (`break` imediato).

**Correção**: Com o mecanismo de retry, erros transitórios são tolerados. Se um erro persistir após todas as tentativas, o crawler encerra e reporta, mas os dados já salvos até o momento são preservados.

---

### 10. Falta de encerramento gracioso
**Impacto**: Sinais do sistema operacional (Ctrl+C) não eram tratados, podendo deixar arquivos abertos ou dados inconsistentes.

**Correção**: O programa escuta `SIGINT` e cancela o contexto global, permitindo que o loop principal termine de forma controlada e feche o arquivo de saída.

---

## Correção adicional após testes

### Problema identificado na execução: `getNextPage` não encontrava a próxima página
Durante a primeira execução, o crawler parava após a página 1 porque a função `getNextPage` esperava um elemento `<li>` com a classe `"next"`. No entanto, a estrutura HTML do site pode mudar, e a classe `"next"` pode estar aplicada a outras tags (ex.: `<span>`).

**Impacto**: Apenas 20 livros eram coletados, em vez dos 1000 disponíveis. O processo era encerrado precocemente.

**Correção**: A busca pelo link "próximo" agora localiza qualquer elemento HTML com a classe `"next"`, independentemente da tag, e então extrai o atributo `href` do primeiro filho `<a>` encontrado. Isso torna a navegação mais genérica e robusta contra variações no layout.

**Resultado verificado**: Após a correção, o crawler percorreu com sucesso as 50 páginas e salvou os 1000 livros no arquivo `books.jsonl`.

---

## Bibliotecas adicionais utilizadas

- **`github.com/temoto/robotstxt`**: para interpretar corretamente as regras do `robots.txt`. É uma biblioteca madura e amplamente utilizada, garantindo que o crawler se comporte como um agente ético.
- **`golang.org/x/net/html`** (mantida): parser HTML da própria equipe Go, suficiente para a tarefa.

---

## Como executar

```bash
go mod init crawler
go get github.com/temoto/robotstxt
go get golang.org/x/net/html
go run crawler.go