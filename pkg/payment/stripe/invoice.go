package stripe

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// SendInvoice makes a Stripe invoice and emails it.
func (g *Gateway) SendInvoice(ctx context.Context, req *payment.GatewayInvoice) (*payment.Session, error) {
	cus, err := g.customer(ctx, req.Customer, nil)
	if err != nil {
		return nil, err
	}
	cur := strings.ToLower(req.Currency)
	f := url.Values{"customer": {cus}, "currency": {cur}, "collection_method": {"send_invoice"}, "auto_advance": {"false"},
		"pending_invoice_items_behavior": {"exclude"}}
	if req.DueAt.After(time.Now()) {
		f.Set("due_date", strconv.FormatInt(req.DueAt.Unix(), 10))
	} else {
		f.Set("days_until_due", "0")
	}
	if req.Memo != "" {
		f.Set("description", req.Memo)
	}
	for k, v := range req.Metadata {
		f.Set("metadata["+k+"]", v)
	}
	f.Set("metadata[payment_id]", req.PaymentID)
	f.Set("metadata[reference]", req.Reference)
	var in invoice
	if err := g.call(ctx, http.MethodPost, "/v1/invoices", f, &in); err != nil {
		return nil, err
	}
	if err := g.fillInvoice(ctx, req, cus, &in); err != nil {
		// a draft can only be deleted, and a final invoice only voided
		c, path := context.WithoutCancel(ctx), "/v1/invoices/"+url.PathEscape(in.ID)
		if g.call(c, http.MethodDelete, path, nil, nil) != nil {
			if verr := g.call(c, http.MethodPost, path+"/void", url.Values{}, nil); verr != nil {
				return nil, fmt.Errorf("%w; and the invoice %s couldn't be voided, so void it in Stripe's dashboard: %v", err, in.ID, verr)
			}
		}
		return nil, err
	}
	return &payment.Session{GatewayRef: in.ID, Action: payment.Action{Type: payment.ActionRedirect, URL: in.HostedURL}}, nil
}

func (g *Gateway) fillInvoice(ctx context.Context, req *payment.GatewayInvoice, cus string, in *invoice) error {
	lines := req.Lines()
	if lines == nil {
		lines = []payment.Item{{Name: payment.Pick(req.Description, "Order "+req.Reference), Quantity: 1, UnitAmount: req.Amount}}
	}
	for _, it := range lines {
		name := it.Name
		if it.Quantity > 1 {
			name = fmt.Sprintf("%d × %s", it.Quantity, name)
		}
		if err := g.call(ctx, http.MethodPost, "/v1/invoiceitems", url.Values{"customer": {cus}, "invoice": {in.ID},
			"currency": {strings.ToLower(req.Currency)}, "description": {name},
			"amount": {strconv.FormatInt(it.UnitAmount*int64(it.Quantity), 10)}}, nil); err != nil {
			return err
		}
	}
	path := "/v1/invoices/" + url.PathEscape(in.ID)
	if err := g.call(ctx, http.MethodPost, path+"/finalize", url.Values{"auto_advance": {"false"}}, in); err != nil {
		return err
	}
	return g.call(ctx, http.MethodPost, path+"/send", url.Values{}, in)
}

// VoidInvoice voids an unpaid invoice.
func (g *Gateway) VoidInvoice(ctx context.Context, p *payment.Payment) (*payment.Update, error) {
	if err := g.call(ctx, http.MethodPost, "/v1/invoices/"+url.PathEscape(p.GatewayRef)+"/void", url.Values{}, nil); err != nil {
		return nil, err
	}
	return &payment.Update{Status: payment.StatusCanceled, Event: "invoice voided"}, nil
}

func isInvoice(ref string) bool { return strings.HasPrefix(ref, "in_") }

func (in *invoice) update() *payment.Update {
	u := &payment.Update{PaymentID: in.Metadata["payment_id"], GatewayRef: in.ID}
	switch in.Status {
	case "paid":
		u.Status = payment.StatusPaid
	case "void":
		u.Status = payment.StatusCanceled
	default:
		u.Ignore = true
	}
	return u
}

func (g *Gateway) invoice(ctx context.Context, id string) (*invoice, error) {
	var in invoice
	err := g.call(ctx, http.MethodGet, "/v1/invoices/"+url.PathEscape(id), nil, &in)
	return &in, err
}

// invoiceIntent finds the payment intent that paid an invoice.
func (g *Gateway) invoiceIntent(ctx context.Context, id string) (string, error) {
	in, err := g.invoice(ctx, id)
	if err != nil {
		return "", err
	}
	if pi := idOf(in.PaymentIntent); pi != "" {
		return pi, nil
	}
	// newer API versions list an invoice's payments apart
	var out struct {
		Data []struct {
			Payment struct {
				PaymentIntent any `json:"payment_intent"`
			} `json:"payment"`
		} `json:"data"`
	}
	q := url.Values{"invoice": {id}, "status": {"paid"}}
	if err := g.call(ctx, http.MethodGet, "/v1/invoice_payments?"+q.Encode(), nil, &out); err != nil {
		return "", err
	}
	for _, d := range out.Data {
		if pi := idOf(d.Payment.PaymentIntent); pi != "" {
			return pi, nil
		}
	}
	return "", fmt.Errorf("stripe: invoice %s has no card payment", id)
}
