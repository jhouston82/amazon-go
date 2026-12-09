package amazon

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// orderListPage renders one order-history page with the given order IDs.
func orderListPage(ids []string) string {
	var b strings.Builder
	b.WriteString("<html><title>Your Orders</title><body>")
	for _, id := range ids {
		fmt.Fprintf(&b, `<div class="js-order-card"><div>Order placed November 26, 2026</div>`+
			`<div>Order Total $10.00</div><a href="/gp/css/summary/print.html?orderID=%s">Order details</a></div>`, id)
	}
	b.WriteString("</body></html>")
	return b.String()
}

// A full page that includes a digital order (skipped by the parser) must not
// end pagination: paging follows the cards on the page, not the orders kept.
func TestFetchYearOrders_DigitalOrderDoesNotStopPaging(t *testing.T) {
	page1 := []string{"D01-0000000-0000000"}
	for i := 1; i <= 9; i++ {
		page1 = append(page1, fmt.Sprintf("111-0000000-000000%d", i))
	}
	page2 := []string{"112-0000000-0000001", "112-0000000-0000002", "112-0000000-0000003"}

	restore := replaceDefaultTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		ids := page1
		switch req.URL.Query().Get("startIndex") {
		case "":
		case "10":
			ids = page2
		default:
			ids = nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(orderListPage(ids))),
			Request:    req,
		}, nil
	}))
	t.Cleanup(restore)

	cookieFile := t.TempDir() + "/cookies.json"
	store, err := NewCookieStore(cookieFile)
	if err != nil {
		t.Fatal(err)
	}
	addEssentialTestCookies(store)
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(WithCookieFile(cookieFile), WithAutoSave(false), WithRateLimit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.fetchYearOrders(2026, NewParser(), FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 12 {
		t.Fatalf("got %d orders, want 12 (9 from page 1 + 3 from page 2)", len(got))
	}
}

// Amazon answers a throttled client with a CAPTCHA page. That must surface as
// an error, not as an empty order history that looks like "no new orders".
func TestParseOrderList_CaptchaPageIsAnError(t *testing.T) {
	html := `<html><body><form method="get" action="/errors/validateCaptcha">` +
		`<p>Enter the characters you see below</p><img src="https://images-na.ssl-images-amazon.com/captcha/abc/Captcha_xyz.jpg"></form></body></html>`
	_, err := NewParser().ParseOrderList(strings.NewReader(html))
	if err == nil || !strings.Contains(err.Error(), "CAPTCHA") {
		t.Fatalf("expected CAPTCHA error, got %v", err)
	}
}

// A year whose order list cannot be read (CAPTCHA, expired session) must fail
// the fetch; returning zero orders would look like a quiet day.
func TestFetchOrders_UnreadableYearIsAnError(t *testing.T) {
	restore := replaceDefaultTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`<html><body><form action="/errors/validateCaptcha"></form></body></html>`)),
			Request:    req,
		}, nil
	}))
	t.Cleanup(restore)

	cookieFile := t.TempDir() + "/cookies.json"
	store, err := NewCookieStore(cookieFile)
	if err != nil {
		t.Fatal(err)
	}
	addEssentialTestCookies(store)
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(WithCookieFile(cookieFile), WithAutoSave(false), WithRateLimit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.FetchOrders(context.Background(), FetchOptions{Year: 2026}); err == nil {
		t.Fatal("expected an error when the order list is a CAPTCHA page")
	}
}

// Amazon lists orders newest first, so once a page's orders are all older
// than the requested start date there is nothing more to read. A 14-day sync
// must not walk the whole year's history (that is what gets throttled).
func TestFetchYearOrders_StopsAfterPageOlderThanStartDate(t *testing.T) {
	requested := map[string]bool{}
	restore := replaceDefaultTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		idx := req.URL.Query().Get("startIndex")
		requested[idx] = true
		date := "December 1, 2026"
		if idx != "" {
			date = "October 1, 2026" // page 2 and beyond: older than the window
		}
		var b strings.Builder
		b.WriteString("<html><title>Your Orders</title><body>")
		for i := 0; i < 10; i++ {
			fmt.Fprintf(&b, `<div class="js-order-card"><div>Order placed %s</div><div>Order Total $10.00</div>`+
				`<a href="/gp/css/summary/print.html?orderID=11%s-0000000-000000%d">Order details</a></div>`, date, map[bool]string{true: "1", false: "2"}[idx == ""], i)
		}
		b.WriteString("</body></html>")
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(b.String())), Request: req}, nil
	}))
	t.Cleanup(restore)

	cookieFile := t.TempDir() + "/cookies.json"
	store, err := NewCookieStore(cookieFile)
	if err != nil {
		t.Fatal(err)
	}
	addEssentialTestCookies(store)
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(WithCookieFile(cookieFile), WithAutoSave(false), WithRateLimit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 11, 24, 0, 0, 0, 0, time.Local)
	if _, err := client.fetchYearOrders(2026, NewParser(), FetchOptions{StartDate: start}); err != nil {
		t.Fatal(err)
	}
	if requested["20"] {
		t.Fatalf("kept paging past a page entirely older than the start date: %v", requested)
	}
}
