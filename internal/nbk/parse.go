package nbk

import (
	"encoding/xml"
	"errors"
	"fmt"
	"strconv"

	"github.com/tenzy19/fxrates/internal/domain"
)

type document struct {
	XMLName xml.Name `xml:"rates"`
	Date    string   `xml:"date"`
	Info    *string  `xml:"info"` // есть только тогда, когда курсов на дату нет
	Items   []item   `xml:"item"`
}

type item struct {
	Name  string `xml:"fullname"`
	Code  string `xml:"title"`
	Value string `xml:"description"`
	Quant string `xml:"quant"`
}

// parse разбирает ответ источника и проверяет, что он относится к нужной дате.
// Ответ принимается целиком или не принимается совсем.
func parse(body []byte, date domain.Date) (domain.Sheet, error) {
	var doc document
	if err := xml.Unmarshal(body, &doc); err != nil {
		return domain.Sheet{}, fmt.Errorf("decode source XML: %w", err)
	}
	if doc.Date != sourceDate(date) {
		return domain.Sheet{}, fmt.Errorf("source answered for date %q", doc.Date)
	}

	if len(doc.Items) == 0 {
		if doc.Info != nil {
			return domain.Sheet{}, domain.ErrNoRates
		}
		// Ни курсов, ни объяснения. Считать это «данных нет» нельзя: формат мог измениться.
		return domain.Sheet{}, errors.New("source XML has neither rates nor info")
	}

	rates := make([]domain.Rate, 0, len(doc.Items))
	for _, it := range doc.Items {
		scaled, err := domain.ParseScaledRate(it.Value)
		if err != nil {
			return domain.Sheet{}, fmt.Errorf("%s: %w", it.Code, err)
		}
		quant, err := strconv.ParseInt(it.Quant, 10, 64)
		if err != nil {
			return domain.Sheet{}, fmt.Errorf("%s: quant: %w", it.Code, err)
		}
		rates = append(rates, domain.Rate{Currency: it.Code, Name: it.Name, Scaled: scaled, Quant: quant})
	}
	return domain.NewSheet(date, rates)
}

// sourceDate пишет дату так, как её понимает источник: 28.12.2026.
func sourceDate(d domain.Date) string {
	return fmt.Sprintf("%02d.%02d.%04d", d.Day, d.Month, d.Year)
}
