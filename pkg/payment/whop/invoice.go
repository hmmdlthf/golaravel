package whop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

type whopInvoice struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Link   string `json:"checkout_link"` // pay_….<token>, while the invoice is open
}

// page is where the customer pays.
func (g *Gateway) invoicePage(in *whopInvoice) payment.Action {
	id, token, ok := strings.Cut(in.Link, ".")
	if !ok || id != in.ID {
		return payment.Action{Type: payment.ActionRedirect, URL: in.Link}
	}
	site := "https://whop.com"
	if g.cfg.Test() {
		site = "https://sandbox.whop.com"
	}
	return payment.Action{Type: payment.ActionRedirect,
		URL: site + "/checkout/" + url.PathEscape(id) + "/?" + url.Values{"token": {token}}.Encode()}
}

// SendInvoice drafts the invoice and has Whop email it.
func (g *Gateway) SendInvoice(ctx context.Context, req *payment.GatewayInvoice) (*payment.Session, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	lines := req.Lines()
	if lines == nil {
		lines = []payment.Item{{Name: payment.Pick(req.Description, "Order "+req.Reference), Quantity: 1, UnitAmount: req.Amount}}
	}
	var items []map[string]any
	for _, it := range lines {
		items = append(items, map[string]any{"quantity": it.Quantity, "variant": map[string]any{
			"billing_type": "one_time", "currency": strings.ToLower(req.Currency), "title": cut(it.Name, 80),
			"initial_price": json.Number(payment.Decimal(it.UnitAmount, req.Currency)), "allow_multiple_quantity": true,
		}})
	}
	meta := map[string]string{}
	for k, v := range req.Metadata {
		meta[k] = v
	}
	meta["payment_id"], meta["reference"] = req.PaymentID, req.Reference
	in := map[string]any{"account_id": account, "email_address": req.Customer.Email, "metadata": meta, "items": items}
	if n := req.Customer.Name(); n != "" {
		in["customer_name"] = n
	}
	if req.Memo != "" {
		in["memo"] = req.Memo
	}
	if req.DueAt.After(time.Now()) {
		in["due_at"] = req.DueAt.UTC().Format(time.RFC3339)
	}
	var out whopInvoice
	if err := g.call(ctx, http.MethodPost, "/invoices", in, &out); err != nil {
		return nil, err
	}
	path := "/invoices/" + url.PathEscape(out.ID)
	if err := g.call(ctx, http.MethodPost, path+"/send", map[string]any{}, &out); err != nil {
		// Whop would send the draft by itself on its due date
		if verr := g.call(context.WithoutCancel(ctx), http.MethodPost, path+"/void", map[string]any{}, nil); verr != nil {
			return nil, fmt.Errorf("%w; and the draft %s couldn't be voided, so void it in Whop's dashboard: %v", err, out.ID, verr)
		}
		return nil, err
	}
	return &payment.Session{GatewayRef: out.ID, Action: g.invoicePage(&out)}, nil
}

// VoidInvoice voids an unpaid invoice.
func (g *Gateway) VoidInvoice(ctx context.Context, p *payment.Payment) (*payment.Update, error) {
	var out whopInvoice
	if err := g.call(ctx, http.MethodPost, "/invoices/"+url.PathEscape(p.GatewayRef)+"/void", map[string]any{}, &out); err != nil {
		return nil, err
	}
	if out.Status != "void" {
		return nil, fmt.Errorf("whop: the invoice is still %s", payment.Pick(out.Status, "there"))
	}
	return &payment.Update{Status: payment.StatusCanceled, Event: "invoice voided"}, nil
}
