package main

import (
	"bytes"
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

const MANIFEST_JSON = `{"name":"Lexi","start_url":"/","display":"standalone","description":"Web dictionary application","icons":[{"src":"/icon/192.png","sizes":"192x192","type":"image/png"},{"src":"/icon/512.png","sizes":"512x512","type":"image/png"}]}`

var ItemColsOrder = [11]string{
	"id",
	"expression",
	"meaning",
	"examples",
	"synonyms",
	"level",
	"frequency",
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
	ItemSortNone ItemSortOrder = iota

	ItemSortByAddedAtDesc
	ItemSortByAddedAtAsc

	ItemSortByLevelDesc
	ItemSortByLevelAsc

	ItemSortByFrequencyDesc
	ItemSortByFrequencyAsc
)

func ItemSortOrderFromQuery(query url.Values) ItemSortOrder {
	switch query.Get("so") {
	case "1":
		return ItemSortByAddedAtDesc
	case "2":
		return ItemSortByAddedAtAsc

	case "3":
		return ItemSortByLevelDesc
	case "4":
		return ItemSortByLevelAsc

	case "5":
		return ItemSortByFrequencyDesc
	case "6":
		return ItemSortByFrequencyAsc

	default:
		return ItemSortNone
	}
}

func SortItemSeq(seq []Item, order ItemSortOrder) []Item {
	if order == ItemSortNone {
		return seq
	}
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
		Translation: strings.Split(record[7], US),
		Forms:       strings.Split(record[8], US),
		Note:        record[9],
		AddedAt:     record[10],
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

func BasketPath(basket string) string {
	return fmt.Sprintf("basket/%s", basket)
}

type ItemHtmlFormData struct {
	Basket string
	Item   Item
}

type Page struct {
	Body template.HTML
}

func basket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	fmt.Println(id)

	w.Header().Set("Content-Type", "text/html")

	data := ItemHtmlFormData{
		Basket: id,
	}

    data.Item.Examples = append(data.Item.Examples, "hello, world")
    data.Item.Examples = append(data.Item.Examples, "hello, world 1")

	var body bytes.Buffer
	itemTmpl, err := template.ParseFiles("./templates/item-form.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	err = itemTmpl.Execute(&body, data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	pageTmpl, err := template.ParseFiles("./templates/page.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	err = pageTmpl.Execute(w, template.HTML(body.String()))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

func home(w http.ResponseWriter, r *http.Request) {

	w.Header().Set("Content-Type", "text/html")

	body := template.HTML(`<h1>HELLO, WORLD!!!</h1><a href="./about">ABOUT_PAGE</a>`)

	tmpl, _ := template.ParseFiles("./templates/page.html")

	tmpl.Execute(w, body)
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
			query := r.URL.Query()
			filter := ItemFilterModelFromQuery(query).AsFunc()
			sortOrder := ItemSortOrderFromQuery(query)
			limit := -1
			if query.Has("limit") {
				if v, err := strconv.Atoi(query.Get("limit")); err == nil {
					limit = v
				}
			}
			ReadItem("", limit, filter, sortOrder)
		}
	default:
		resp.Error = fmt.Sprintf("unknow api object: '%s'", obj)
		w.WriteHeader(404)
		json.NewEncoder(w).Encode(resp)
	}
}

func icon(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[1:]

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

	os.Mkdir("basket", 0755)

	mux := http.NewServeMux()

	mux.HandleFunc("/", home)
	mux.HandleFunc("/icon/{icon}", icon)
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(MANIFEST_JSON))
	})
	mux.HandleFunc("/api/{obj}/{action}", api)
	mux.HandleFunc("/basket/{id}/", basket)

	fmt.Println("Server running at http://localhost:" + *port)
	http.ListenAndServe(":"+*port, mux)
}
