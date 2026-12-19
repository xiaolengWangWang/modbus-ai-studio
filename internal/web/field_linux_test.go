package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Use the embedded scripts, the real authenticated HTTP endpoints and the
// simulator. Capture the blobs before Chrome would write them to disk.
func TestFieldBrowser(t *testing.T) {
	chrome, err := exec.LookPath("google-chrome")
	if err != nil {
		t.Skip("Chrome unavailable")
	}
	e := newEnv(t)
	e.login()
	cfg := TableConfig{Slave: 1, Function: 3, Address: "0", Count: 2, IntervalMs: 60000, Name: "water"}
	if e.call("POST", "/api/connect", ConnConfig{Mode: "tcp", Simulator: true}, nil) != 200 ||
		e.call("POST", "/api/tables", cfg, nil) != 200 {
		t.Fatal("simulator setup failed")
	}
	e.wait("读取", func(v stateView) bool { return len(v.Tables) == 1 && v.Tables[0].Status == "ok" })
	before := e.srv.packets.last()
	page, err := static.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", e.srv.Handler())
	mux.HandleFunc("GET /test", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(strings.Replace(string(page), "</body>", fieldBrowserScript+"</body>", 1)))
	})
	// Chrome dumps the page on load. Keep one image pending until the
	// asynchronous API requests and Blob reads finish in real time.
	gate, release := context.WithCancel(context.Background())
	mux.HandleFunc("GET /wait-for-field", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-gate.Done():
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /field-finished", func(w http.ResponseWriter, _ *http.Request) {
		release()
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, chrome, "--headless", "--disable-gpu", "--no-first-run",
		"--user-data-dir="+t.TempDir(), "--dump-dom", server.URL+"/test").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "<body>field-ok</body>") {
		t.Fatalf("browser: %v: %s", err, out[max(0, len(out)-1600):])
	}
	if e.srv.packets.last() != before {
		t.Fatal("unexpected device traffic")
	}
}

const fieldBrowserScript = `<img hidden src="/wait-for-field" alt=""><script>
document.addEventListener('DOMContentLoaded', async () => {
  const assert = (ok, what) => { if (!ok) throw Error(what) }
  const wait = async (test, what) => {
    for (let i=0;i<500;i++) {
      if (test()) return
      await new Promise(resolve => setTimeout(resolve, 10))
    }
    throw Error(what+' '+$('field-message').textContent+' '+$('export-summary').textContent)
  }
  const click = selector => document.querySelector(selector).click()
  const change = (id, value) => {
    $(id).value=value
    $(id).dispatchEvent(new Event('change', {bubbles:true}))
  }
  let blob, filename
  const create = URL.createObjectURL.bind(URL)
  URL.createObjectURL = data => { blob=data; return create(data) }
  HTMLAnchorElement.prototype.click = function() { filename=this.download }
  try {
    await wait(() => !$('login').hidden, 'login')
    await api('POST','/api/login',{password:'test-口令'})
    render(await api('GET','/api/state'))
    $('login').hidden=true
    $('app').hidden=false
    click('#field-open')
    await wait(() => document.querySelector('#health-result tbody tr'), 'health')
    click('#health-result button')
    assert(filename.endsWith('.txt') && blob.size>0, 'health download')
    click('[data-field=checklist]')
    await wait(() => !$('check-result').hidden, 'checklist')
    assert(document.querySelectorAll('#check-grid tbody tr').length===2, 'rows')
    change('check-filter','失败')
    assert(!document.querySelector('#check-grid tbody tr'), 'failed filter')
    const digest=$('check-digest').textContent.split(' ').pop()
    for (const button of document.querySelectorAll('[data-report]')) {
      button.click()
      assert(digest.length===64 && (await blob.text()).includes(digest) &&
        filename.endsWith('.'+button.dataset.report), 'report '+button.dataset.report)
    }
    click('[data-field=export]')
    change('field-table',String(state.tables[0].id))
    assert($('export-device').value==='water', 'table select')
    change('export-mode','tcp')
    change('export-address','localhost:502')
    for (const target of ['telegraf','viscada','nodered']) {
      change('export-target',target)
      assert($('export-result').hidden, 'stale preview')
      if (target==='nodered') {
        change('export-mode','rtu')
        change('export-address','/dev/ttyUSB0')
      }
      click('#export-form button')
      await wait(() => !$('export-result').hidden, target)
      assert(!$('export-actions').hidden, target+' '+$('export-issues').textContent)
      click('#export-save')
      const bytes=new Uint8Array(await blob.arrayBuffer())
      const content=new TextDecoder('utf-8', {ignoreBOM:true}).decode(bytes)
      assert(content.length>0 && content===$('export-preview').textContent && filename.includes(target), target+' file')
      if (target==='viscada') assert(content.charCodeAt(0)===0xfeff, 'CSV BOM')
      if (target==='nodered') assert(Array.isArray(JSON.parse(content)), 'flow')
    }
    change('export-frame','7N1')
    click('#export-form button')
    await wait(() => !$('export-result').hidden, 'invalid RTU')
    assert($('export-actions').hidden && !$('export-preview').textContent, 'invalid export')
    document.body.textContent='field-ok'
  } catch (e) { document.body.textContent='field-error '+e.stack }
  finally { fetch('/field-finished') }
})
</script>`
