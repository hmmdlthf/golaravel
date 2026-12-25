// TraySpool from a web page: TraySpool.connect() answers with a client, or null when the app does
// not run on this computer or its user did not allow the site.
//
//   var tray = await TraySpool.connect();
//   if (tray) await tray.print({id: 'labels-1', kind: 'label', printer: {role: 'label'}, data: doc});
//
// The protocol: https://github.com/hmmdlthf/trayspool/blob/main/docs/PROTOCOL.md
var TraySpool = {
  connect: function (address, wait) {
    return new Promise(function (resolve) {
      var ws, settled = false, jobs = {}, asked = [];
      function end(client) { if (!settled) { settled = true; resolve(client); } }
      try { ws = new WebSocket(address || 'ws://127.0.0.1:17890'); } catch (e) { return end(null); }
      // the user of a new site is asked in TraySpool, which waits a minute for the answer
      setTimeout(function () { if (!settled) { end(null); ws.close(); } }, wait || 65000);
      ws.onclose = function () {
        end(null);
        Object.keys(jobs).forEach(function (id) { jobs[id].reject(new Error('The connection to TraySpool was lost')); });
        jobs = {};
        asked.splice(0).forEach(function (a) { a.reject(new Error('The connection to TraySpool was lost')); });
      };
      ws.onmessage = function (e) {
        var m; try { m = JSON.parse(e.data); } catch (x) { return; }
        if (m.type === 'hello') {
          return end({
            features: m.features || [],
            close: function () { ws.close(); },
            // print resolves once the printer's queue has the job. The same id prints once.
            print: function (job) {
              return new Promise(function (ok, no) {
                jobs[job.id] = {resolve: ok, reject: no};
                ws.send(JSON.stringify(Object.assign({type: 'print'}, job)));
              });
            },
            // ask sends a message and resolves with the answer of the given type.
            ask: function (message, answer) {
              return new Promise(function (ok, no) {
                asked.push({type: answer, resolve: ok, reject: no});
                ws.send(JSON.stringify(message));
              });
            }
          });
        }
        if (m.type === 'job.status' && jobs[m.id] && (m.state === 'done' || m.state === 'failed')) {
          var j = jobs[m.id];
          delete jobs[m.id];
          return m.state === 'done' ? j.resolve() : j.reject(new Error(m.error || 'It could not be printed'));
        }
        if (m.type === 'error') {
          var ids = Object.keys(jobs), err = new Error(m.message || m.code);
          if (asked.length) asked.shift().reject(err);
          else if (ids.length) { jobs[ids[0]].reject(err); delete jobs[ids[0]]; }
          return;
        }
        for (var i = 0; i < asked.length; i++) if (asked[i].type === m.type) return asked.splice(i, 1)[0].resolve(m);
      };
    });
  }
};
