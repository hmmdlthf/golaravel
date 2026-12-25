// Reports what a visitor does on this page to golaravel's pkg/visits. It
// never reads what is typed, only the names of the form's fields.
(function () {
  var tag = document.currentScript, nav = navigator;
  var to = tag && tag.getAttribute('data-to');
  if (!to || !window.fetch || !Element.prototype.closest) return;
  if (nav.globalPrivacyControl || nav.doNotTrack === '1') return;

  var queue = [], ready = false, timer;

  // only the labels of an ad, never the rest of the address
  var labels = location.search.replace(/^\?/, '').split('&').filter(function (p) {
    return /^(utm_(source|medium|campaign)|gclid|gbraid|wbraid|ttclid|msclkid|li_fat_id|fbclid)=/.test(p);
  }).map(function (p) { return p.slice(0, 300); }).join('&');
  var from = document.referrer.split(/[?#]/)[0].slice(0, 300);

  function add(kind, name, more) {
    var e = { k: kind, n: name, t: Date.now() };
    if (more) for (var x in more) e[x] = more[x];
    queue.push(e);
    if (!ready) return;
    clearTimeout(timer);
    timer = setTimeout(send, 1000);
  }

  function take() {
    var now = Date.now();
    return JSON.stringify({ p: location.pathname, r: from, q: labels, e: queue.splice(0, 50).map(function (e) {
      return { k: e.k, n: e.n, v: e.v, s: e.s, a: now - e.t };
    }) });
  }

  function post(body) {
    return fetch(to, { method: 'POST', body: body, keepalive: true, credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' } });
  }

  function send() {
    clearTimeout(timer);
    while (queue.length) post(take()).catch(function () {});
  }

  add('page', location.pathname);
  // the rest waits for the first answer, which brings the visitor's number
  post(take()).then(function () { ready = true; if (queue.length) send(); }, function () {});

  // how long the page is looked at
  var since = document.visibilityState === 'visible' ? Date.now() : 0;
  function look() {
    if (document.visibilityState === 'visible') { since = since || Date.now(); return; }
    leave();
  }
  function leave() {
    var s = since ? Math.round((Date.now() - since) / 1000) : 0;
    since = 0;
    if (s > 0) add('leave', location.pathname, { s: s });
    while (queue.length) {
      var body = take();
      if (!nav.sendBeacon || !nav.sendBeacon(to, new Blob([body], { type: 'application/json' }))) post(body).catch(function () {});
    }
  }
  document.addEventListener('visibilitychange', look);
  addEventListener('pagehide', leave);
  addEventListener('pageshow', function (e) { if (e.persisted) { since = Date.now(); add('page', location.pathname); } });

  document.addEventListener('click', function (e) {
    var el = e.target.closest && e.target.closest('[data-visit]');
    if (el) add('click', el.getAttribute('data-visit'));
  }, true);

  // a part counts once it crosses the middle of the screen
  if (window.IntersectionObserver) {
    var seen = new IntersectionObserver(function (list) {
      list.forEach(function (i) {
        if (!i.isIntersecting) return;
        seen.unobserve(i.target);
        add('section', i.target.getAttribute('data-visit-section'));
      });
    }, { rootMargin: '-50% 0px -50% 0px' });
    [].forEach.call(document.querySelectorAll('[data-visit-section]'), function (el) { seen.observe(el); });
  }

  var started = {}, last = '';
  function typed(e) {
    var form = e.target.closest && e.target.closest('[data-visit-form]');
    var field = e.target.name;
    if (!form || !field || e.target.type === 'hidden') return;
    var name = form.getAttribute('data-visit-form');
    if (!started[name]) { started[name] = true; add('start', name); }
    if (last === name + ' ' + field) return;
    last = name + ' ' + field;
    add('field', name, { v: field });
  }
  document.addEventListener('input', typed, true);
  document.addEventListener('change', typed, true);
  document.addEventListener('submit', function (e) {
    var name = e.target.getAttribute('data-visit-form');
    if (name) add('submit', name);
  }, true);
})();
