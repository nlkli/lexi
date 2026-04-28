package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const US = "\x1f"
const PROMPT_TEMPL = `
	`

const MANIFEST_JSON = `
{
  "name": "Lexi",
  "start_url": "/",
  "display": "standalone",
  "description": "Web dictionary application",
  "icons": [
    {
      "src": "/icon/192.png",
      "sizes": "192x192",
      "type": "image/png"
    },
    {
      "src": "/icon/512.png",
      "sizes": "512x512",
      "type": "image/png"
    }
  ]
}
`

var ItemColsOrder = [12]string{
	"id",
	"expression",
	"meaning",
	"examples",
	"synonyms",
	"level",
	"frequency",
	"modernity",
	"translation",
	"forms",
	"note",
	"added_at",
}

func GenItemId() string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	var result strings.Builder
	for range 12 {
		result.WriteByte(charset[rand.IntN(len(charset))])
	}
	return result.String()
}

// Item — карточка лексической единицы (слово, фраза, фразовый глагол).
// Представляет единицу языка для понимания, запоминания и активного использования.
type Item struct {
	Id string `json:"id"`

	// Expression — слово или фраза (lemma или фиксированное выражение)
	// Примеры: "run", "take off", "make a decision"
	Expression string `json:"expression"`

	// Meaning — основные значения (простые английские определения)
	Meaning []string `json:"meaning"`

	// Examples — реальные примеры использования слова.
	Examples []string `json:"examples"`

	// Synonyms — синонимы.
	Synonyms []string `json:"synonyms"`

	// Level — уровень сложности по шкале CEFR.
	// Возможные значения: A1, A2, B1, B2, C1, C2
	Level string `json:"level"`

	// Frequency — важность/частота (1–5)
	Frequency string `json:"frequency"`

	// Modernity — актуальность (1–3)
	Modernity string `json:"modernity"`

	// Translation — переводы на русский (аналог слова).
	Translation []string `json:"translation"`

	// Forms — ключевые формы (если применимо)
	// run → ran → running, take → took → taken
	Forms []string `json:"forms"`

	// Note — личные заметки (ассоциации, ошибки, контекст)
	Note string `json:"note"`

	// UnixTimestemp
	AddedAt string `json:"added_at"`
}

type ItemSortOrder int

const (
	ItemSortByAddedAtDesc ItemSortOrder = iota
	ItemSortByAddedAtAsc

	ItemSortByLevelDesc
	ItemSortByLevelAsc

	ItemSortByFrequencyDesc
	ItemSortByFrequencyAsc

	ItemSortByModernityDesc
	ItemSortByModernityAsc
)

func SortItemSeq(seq []Item, order ItemSortOrder) []Item {
	toInt := func(s string) int {
		v, err := strconv.Atoi(s)
		if err != nil {
			return 0
		}
		return v
	}
	levelRank := func(level string) int {
		switch level {
		case "A1":
			return 1
		case "A2":
			return 2
		case "B1":
			return 3
		case "B2":
			return 4
		case "C1":
			return 5
		case "C2":
			return 6
		default:
			return 0
		}
	}
	sort.Slice(seq, func(i, j int) bool {
		a, b := seq[i], seq[j]

		switch order {

		case ItemSortByAddedAtAsc:
			return toInt(a.AddedAt) < toInt(b.AddedAt)
		case ItemSortByAddedAtDesc:
			return toInt(a.AddedAt) > toInt(b.AddedAt)

		case ItemSortByLevelAsc:
			return levelRank(a.Level) < levelRank(b.Level)
		case ItemSortByLevelDesc:
			return levelRank(a.Level) > levelRank(b.Level)

		case ItemSortByFrequencyAsc:
			return toInt(a.Frequency) < toInt(b.Frequency)
		case ItemSortByFrequencyDesc:
			return toInt(a.Frequency) > toInt(b.Frequency)

		case ItemSortByModernityAsc:
			return toInt(a.Modernity) < toInt(b.Modernity)
		case ItemSortByModernityDesc:
			return toInt(a.Modernity) > toInt(b.Modernity)

		default:
			return a.AddedAt < b.AddedAt
		}
	})

	return seq
}

type ItemFilterModel struct {
	Id               []string
	Level            []string
	Frequency        []string
	Modernity        []string
	ExpressionPrefix string
}

func ItemFilterModelFromQuery(query url.Values) *ItemFilterModel {
	model := &ItemFilterModel{}
	if query.Has("id") {
		model.Id = strings.Split(query.Get("id"), ",")
	}
	if query.Has("l") {
		model.Level = strings.Split(query.Get("l"), ",")
	}
	if query.Has("f") {
		model.Frequency = strings.Split(query.Get("f"), ",")
	}
	if query.Has("m") {
		model.Modernity = strings.Split(query.Get("m"), ",")
	}
	model.ExpressionPrefix = query.Get("ep")
	return model
}

func (m *ItemFilterModel) AsFunc() func(*Item) bool {
	return func(i *Item) bool {
		if len(m.Id) > 0 && slices.Contains(m.Id, i.Id) {
			return true
		}
		if len(m.Level) > 0 && slices.Contains(m.Level, i.Level) {
			return true
		}
		if len(m.Frequency) > 0 && slices.Contains(m.Frequency, i.Frequency) {
			return true
		}
		if len(m.Modernity) > 0 && slices.Contains(m.Modernity, i.Modernity) {
			return true
		}
		s := strings.ToLower(i.Expression)
		if strings.HasPrefix(s, m.ExpressionPrefix) {
			return true
		}
		return false
	}
}

func recordToItem(record []string) Item {
	return Item{
		Id:          record[0],
		Expression:  record[1],
		Meaning:     strings.Split(record[2], US),
		Examples:    strings.Split(record[3], US),
		Synonyms:    strings.Split(record[4], US),
		Level:       record[5],
		Frequency:   record[6],
		Modernity:   record[7],
		Translation: strings.Split(record[8], US),
		Forms:       strings.Split(record[9], US),
		Note:        record[10],
		AddedAt:     record[11],
	}
}

func itemToRecord(item Item) []string {
	return []string{
		item.Id,
		item.Expression,
		strings.Join(item.Meaning, US),
		strings.Join(item.Examples, US),
		strings.Join(item.Synonyms, US),
		item.Level,
		item.Frequency,
		item.Modernity,
		strings.Join(item.Translation, US),
		strings.Join(item.Forms, US),
		item.Note,
		item.AddedAt,
	}
}

func AddItem(path string, item Item) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	stat, err := file.Stat()
	if err != nil {
		return err
	}

	if stat.Size() == 0 {
		if err := writer.Write(ItemColsOrder[:]); err != nil {
			return err
		}
	}

	return writer.Write(itemToRecord(item))
}

func DeleteItem(path string, filter func(*Item) bool) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()

	reader := csv.NewReader(in)
	reader.FieldsPerRecord = len(ItemColsOrder)

	header, err := reader.Read()
	if err != nil {
		return err
	}

	tmpPath := path + ".tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	defer out.Close()

	writer := csv.NewWriter(out)
	defer writer.Flush()

	if err := writer.Write(header); err != nil {
		return err
	}

	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		item := recordToItem(record)

		if filter != nil && filter(&item) {
			continue
		}

		if err := writer.Write(itemToRecord(item)); err != nil {
			return err
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}

	return os.Rename(tmpPath, path)
}

func UpdateItem(path string, update func(*Item)) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = len(ItemColsOrder)

	if _, err := reader.Read(); err != nil {
		return err
	}

	tmpPath := path + ".tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	defer out.Close()

	writer := csv.NewWriter(out)
	defer writer.Flush()

	if err := writer.Write(ItemColsOrder[:]); err != nil {
		return err
	}

	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		item := recordToItem(record)
		update(&item)

		if err := writer.Write(itemToRecord(item)); err != nil {
			return err
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}

	return os.Rename(tmpPath, path)
}

// func WriteItem(path string, items []Item) error {
// 	if len(items) == 0 {
// 		return errors.New("empty items")
// 	}
//
// 	file, err := os.Create(path)
// 	if err != nil {
// 		return err
// 	}
// 	defer file.Close()
//
// 	writer := csv.NewWriter(file)
// 	defer writer.Flush()
//
// 	if err := writer.Write(ItemColsOrder[:]); err != nil {
// 		return err
// 	}
//
// 	for _, i := range items {
// 		if err := writer.Write(itemToRecord(i)); err != nil {
// 			return err
// 		}
// 	}
//
// 	return writer.Error()
// }

func ReadItem(
	path string,
	limit int,
	filter func(*Item) bool,
	sortOrder ItemSortOrder,
) ([]Item, error) {

	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = len(ItemColsOrder)

	if _, err = reader.Read(); err != nil {
		return nil, err
	}

	var items []Item
	for {
		if limit > -1 && len(items) >= limit {
			break
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}

		item := recordToItem(record)
		if filter != nil && !filter(&item) {
			continue
		}

		items = append(items, item)
	}

	return SortItemSeq(items, sortOrder), nil
}

type Page struct {
	Body template.HTML
}

func home(w http.ResponseWriter, r *http.Request) {

	w.Header().Set("Content-Type", "text/html")

	page := Page{
		Body: `
		<h1>HELLO, WORLD!!!</h1>
		<a href="./about">ABOUT_PAGE</a>`,
	}

	tmpl, _ := template.ParseFiles("./templates/page.html")

	tmpl.Execute(w, page)
}

type ApiResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
	Error   string `json:"error,omitempty"`
}

func api(w http.ResponseWriter, r *http.Request) {
	obj := r.PathValue("obj")
	action := r.PathValue("action")

	w.Header().Set("Content-Type", "application/json")

	var resp ApiResponse

	switch obj {
	case "item":
		switch action {
		case "read":
			r.URL.Query()
		}
	default:
		resp.Error = fmt.Sprintf("unknow api object: '%s'", obj)
		w.WriteHeader(404)
		json.NewEncoder(w).Encode(resp)
	}
}

func icon(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[1:]
	fmt.Println(path)

	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "icon not found", 404)
		} else {
			w.WriteHeader(500)
		}
		return
	}
	defer file.Close()

	mime := "image/*"
	idx := strings.LastIndexByte(path, '.')
	if idx > 0 {
		switch path[idx:] {
		case ".ico":
			mime = "image/x-icon"
		case ".png":
			mime = "image/png"
		}
	}

	w.Header().Set("Content-Type", mime)
	if _, err = io.Copy(w, file); err != nil {
		w.WriteHeader(500)
	}
}

func main() {
	port := flag.String("port", "8994", "running port")

	flag.Parse()

	mux := http.NewServeMux()

	mux.HandleFunc("/", home)
	mux.HandleFunc("/icon/{icon}", icon)
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(MANIFEST_JSON))
	})
	mux.HandleFunc("/api/{obj}/{action}", api)

	fmt.Println("Server running at http://localhost:" + *port)
	http.ListenAndServe(":"+*port, mux)
}
