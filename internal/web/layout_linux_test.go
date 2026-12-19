package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercise the embedded UI in real CSS pixels without connecting to a device.
// Chrome is preinstalled on the Linux x64 CI runner.
func TestCompactBrowserLayout(t *testing.T) {
	chrome, err := exec.LookPath("google-chrome")
	if err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" && runtime.GOARCH == "amd64" {
			t.Fatal("Chrome required on the Linux x64 CI runner")
		}
		t.Skip("Google Chrome unavailable")
	}
	page, err := os.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/frame", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(strings.Replace(string(page), "<head>", "<head><script>window.fetch=async()=>({ok:true,json:async()=>({loggedIn:false})})</script>", 1)))
	})
	mux.HandleFunc("/layout", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><meta charset="utf-8"><body><iframe src="/frame"></iframe>
<script>
const frame = document.querySelector('iframe')
window.onload = () => {
  let size
  try {
    const d = frame.contentDocument, q = s => d.querySelector(s)
    const check = (ok, message) => { if (!ok) throw Error(message) }
    const fits = el => el.scrollWidth <= el.clientWidth + 1
    for (const [w,h] of [[1366,768],[1024,650],[800,600],[800,480],[640,400],[480,360],[360,320]]) {
      size = w+'x'+h
      frame.width=w; frame.height=h
      const root = d.documentElement
      check(root.clientWidth > 0 && root.clientWidth <= w, 'invalid viewport')
      q('#login').hidden=true; q('#app').hidden=false
      q('#dock').style.height='900px'
      q('#conn-text').textContent='TCP '+ 'X'.repeat(200)
      check(q('main').clientHeight>=120, 'read area collapsed')
      check(q('#dock').getBoundingClientRect().height<=h*0.61, 'saved dock height')
      check(fits(q('.topbar')) && fits(q('.connbar')), 'connection overflow')
      q('#conn-chip').click()
      if (w<=1100 || h<=780) check(!q('.connbar').offsetHeight, 'fold connection')
      q('#conn-chip').click()
      check(q('.connbar').offsetHeight>0, 'restore connection')
      q('[data-tab="probe"]').click()
      check(!q('#tab-probe').hidden, 'probe tab did not activate')
      check(q('#dock').getBoundingClientRect().height<=h*0.61, 'probe dock height')
      check(fits(q('#tab-probe')) && fits(root), 'probe tab overflow: '+q('#tab-probe').scrollWidth+' / '+q('#tab-probe').clientWidth)
      q('[data-tab="packets"]').click()
      for (const dlg of d.querySelectorAll('dialog')) {
        dlg.showModal()
        check(dlg.offsetHeight<=h && fits(dlg), 'clipped dialog '+dlg.id)
        if (dlg.id==='field') {
          q('[data-field="export"]').click()
          check(fits(dlg) && fits(q('#export-form')), 'field form overflow')
          q('[data-field="health"]').click()
        }
        dlg.close()
      }
      check(fits(root), 'page overflow: '+root.scrollWidth+' / '+root.clientWidth)
    }
    document.body.textContent = 'layout-ok'
  } catch (e) { document.body.textContent = 'layout-error '+size+' '+e.message }
}
</script>`))
	})
	mux.Handle("/", http.FileServer(http.Dir("static")))
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, chrome, "--headless", "--disable-gpu", "--no-first-run",
		"--user-data-dir="+t.TempDir(), "--dump-dom", server.URL+"/layout").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "<body>layout-ok</body>") {
		t.Fatalf("compact layout: %v: %s", err, out[max(0, len(out)-1800):])
	}
}
