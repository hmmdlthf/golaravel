package support

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func opts(o ...string) []any {
	out := make([]any, len(o))
	for i, s := range o {
		out[i] = s
	}
	return out
}

func TestAskUserEndsTheTurn(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t, call("ask_user", map[string]any{
		"intro": "A few questions first.",
		"questions": []any{
			map[string]any{"question": "Which widget do you want", "options": opts("Sales by hour", "- Low stock", "sales by hour")},
			map[string]any{"question": "Who should see it?", "options": opts("Owners", "Cashiers"), "multiple": true},
			map[string]any{"question": "Anything else?"},
		},
	}), text("never used"))
	reply := send(t, svc, "T1", "More widgets please")
	want := `A few questions first.

1. Which widget do you want?
- Sales by hour
- Low stock

2. Who should see it?
☐ Owners
☐ Cashiers

3. Anything else?`
	if reply.SenderType != "ai" || reply.Content != want {
		t.Fatalf("reply: %s\n%s", reply.SenderType, reply.Content)
	}
	if n := len(fake.Requests()); n != 1 {
		t.Fatalf("provider calls: %d", n)
	}
	intro, qs := ParseQuestions(reply.Content)
	if intro != "A few questions first." || !reflect.DeepEqual(qs, []Question{
		{Text: "Which widget do you want?", Options: []string{"Sales by hour", "Low stock"}},
		{Text: "Who should see it?", Options: []string{"Owners", "Cashiers"}, Multiple: true},
		{Text: "Anything else?", Options: []string{}},
	}) {
		t.Fatalf("parsed: %q %+v", intro, qs)
	}
}

func TestAskUserBadArgumentsAskTheModelAgain(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t,
		call("ask_user", map[string]any{"questions": []any{map[string]any{"options": opts("A")}, "x"}}),
		call("ask_user", map[string]any{}),
		text("Sorry."))
	if reply := send(t, svc, "T1", "Hi"); reply.Content != "Sorry." {
		t.Fatalf("reply: %q", reply.Content)
	}
	r := lastPart(fake.Requests()[1].Messages).ToolResult
	if r == nil || !r.IsError || !strings.Contains(r.Content, `question 1: missing argument "question"`) || !strings.Contains(r.Content, "question 2 must be an object") {
		t.Fatalf("result: %+v", r)
	}
}

func TestParseQuestionsLeavesOtherTextAlone(t *testing.T) {
	for _, s := range []string{
		"", "Hello.", "1. Open Sales.\n2. Press New.", "Do this:\n1. Press Save?\nThen wait.",
		"1. Only one question?", "Which one?\n- A\n- B", "1. Which?\n- A\n☐ B", "1. Which?\n- A\n3. Who?",
	} {
		if text, qs := ParseQuestions(s); qs != nil || text != s {
			t.Errorf("%q: %q %+v", s, text, qs)
		}
	}
	// Questions the model wrote as plain text are found too.
	intro, qs := ParseQuestions("I can help.\n\n1. Which branch?\n\n2. متى حدث ذلك؟\n")
	if intro != "I can help." || len(qs) != 2 || qs[1].Text != "متى حدث ذلك؟" {
		t.Errorf("%q %+v", intro, qs)
	}
}

func TestHTTP_QuestionsAndRequests(t *testing.T) {
	a := newApp(t)
	expect(t, a.do("GET", "/support/requests", nil, nil), http.StatusUnauthorized, "unauthenticated")
	expect(t, a.do("GET", "/support/requests", user("u1", "t1"), nil), http.StatusNotFound, "not_found")

	var asked Identity
	a.svc.SetUserRequests(func(_ context.Context, id Identity) ([]UserRequest, error) {
		asked = id
		if id.UserKey == "nothing" {
			return nil, nil
		}
		return []UserRequest{{ID: "REQ-1", Kind: IntakeBug, Summary: "Broken", State: "in_progress", Step: 4, Steps: RequestSteps}}, nil
	})
	if body := decode(t, a.do("GET", "/support/config", user("u1", "t1"), nil)); body["requests"] != true {
		t.Fatalf("config: %v", body)
	}
	w := a.do("GET", "/support/requests", user("u1", "t1"), nil)
	expect(t, w, http.StatusOK, "")
	list := decode(t, w)["requests"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["step"] != float64(4) || asked.UserKey != "u1" || asked.TenantID != "t1" {
		t.Fatalf("requests: %v for %+v", list, asked)
	}
	if got := decode(t, a.do("GET", "/support/requests", user("nothing", "t1"), nil))["requests"]; got == nil {
		t.Fatal("no requests must be an empty list")
	}

	a.fake.Push(call("ask_user", map[string]any{"intro": "Hi.", "questions": []any{map[string]any{"question": "Which?", "options": opts("A", "B")}}}))
	w = a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "1. Mine?\n- x"})
	expect(t, w, http.StatusCreated, "")
	body := decode(t, w)
	reply := body["reply"].(map[string]any)
	if reply["intro"] != "Hi." || len(reply["questions"].([]any)) != 1 {
		t.Fatalf("reply: %v", reply)
	}
	first := body["ticket"].(map[string]any)["messages"].([]any)[0].(map[string]any)
	if _, ok := first["questions"]; ok {
		t.Fatalf("a user's text is never questions: %v", first)
	}
}

// catalogGuide is a guide that knows its screens.
type catalogGuide struct {
	fakeGuide
	asked []string
}

func (g *catalogGuide) Catalog(context.Context, *Ticket) []GuideScreen {
	return []GuideScreen{{Key: "shop.dashboard", Title: "Dashboard"}, {Key: "shop.sales", Title: "Sales"}, {Key: "shop.sales.new", Title: "New sale"}, {Key: "shop.sales.new.fast", Title: "Fast sale"}}
}

func (g *catalogGuide) ScreenDetails(_ context.Context, _ *Ticket, screen string) (string, error) {
	g.asked = append(g.asked, screen)
	if screen != "shop.dashboard" {
		return "", ErrGuideUnknownScreen
	}
	return "Widgets: Sales today, Low stock", nil
}

func TestCatalogIsKnownToTheAssistant(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t,
		call("screen_details", map[string]any{"screen": "shop.dashboard"}),
		call("screen_details", map[string]any{"screen": "shop.secret"}),
		text("You have two."), text("ok"))
	g := &catalogGuide{}
	svc.SetGuide(g)
	if reply := send(t, svc, "T1", "Add dashboard widgets"); reply.Content != "You have two." {
		t.Fatalf("reply: %q", reply.Content)
	}
	reqs := fake.Requests()
	if got := toolNames(reqs[0]); !strings.HasSuffix(got, ",continue_walk,screen_details") {
		t.Fatalf("tools: %s", got)
	}
	for _, want := range []string{"shop.dashboard: Dashboard\nshop.sales: Sales +.new\nshop.sales.new.fast: Fast sale\n", "Never ask the user what the application already has"} {
		if !strings.Contains(reqs[0].System, want) {
			t.Errorf("system lacks %q", want)
		}
	}
	if r := lastPart(reqs[1].Messages).ToolResult; r == nil || r.IsError || r.Content != "Widgets: Sales today, Low stock" {
		t.Fatalf("details: %+v", r)
	}
	if r := lastPart(reqs[2].Messages).ToolResult; r == nil || !r.IsError || !strings.Contains(r.Content, "unknown screen") {
		t.Fatalf("unknown screen: %+v", r)
	}
	// A guide without a catalogue has no such tool.
	svc.SetGuide(&fakeGuide{})
	send(t, svc, "T2", "hi")
	last := fake.Requests()[3]
	if strings.Contains(toolNames(last), "screen_details") || strings.Contains(last.System, "Screens (key") {
		t.Fatal("details offered without a catalogue")
	}
}
