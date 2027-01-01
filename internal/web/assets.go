package web

import "net/http"

// appCSS is the UI stylesheet, adapted from the design mock
// (docs/mock/verto-ui-mock.html): Cloudflare-style dark sidebar, light
// content, white cards, orange accent. Served at /assets/app.css so the
// templ templates stay free of raw CSS braces.
const appCSS = `:root{
  --orange:#f6821f; --orange-d:#e46e00;
  --bg:#f3f4f6; --card:#fff; --line:#e3e5e8;
  --ink:#232429; --dim:#667085; --faint:#98a2b3;
  --green:#15803d; --amber:#b45309; --red:#dc2626; --blue:#175cd3;
  --side:#1d1f24; --side-txt:#b9bfca; --side-on:#fff;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
}
*{box-sizing:border-box;margin:0;padding:0}
body{background:var(--bg);color:var(--ink);font:14.5px/1.55 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}

.shell{display:flex;min-height:100vh}
aside{width:200px;flex:none;background:var(--side);color:var(--side-txt);display:flex;flex-direction:column;padding:14px 10px}
.brand{display:flex;align-items:center;gap:10px;padding:4px 8px 16px}
.brand .logo{width:32px;height:32px;border-radius:8px;background:var(--orange);color:#fff;display:flex;align-items:center;justify-content:center;font-weight:800;font-size:17px}
.brand b{color:#fff;font-size:16.5px;letter-spacing:.2px}
aside nav{display:flex;flex-direction:column;gap:2px}
aside nav a{color:var(--side-txt);text-decoration:none;text-align:left;padding:9px 12px;border-radius:8px;font-size:14px}
aside nav a.on{background:#2c2f36;color:var(--side-on);font-weight:600}
aside nav a:hover{color:var(--side-on)}
aside .bottom{margin-top:auto;padding:8px;font-size:12px;color:#6b7280}

main{flex:1;min-width:0;padding:0 18px 56px;max-width:1020px}
.topbar{display:flex;align-items:center;gap:12px;padding:14px 0;border-bottom:1px solid var(--line);margin-bottom:18px;flex-wrap:wrap}
.topbar h1{font-size:17px;font-weight:700}
.topbar h1 small{color:var(--faint);font-weight:400;font-size:12.5px;margin-left:8px}
.sync{margin-left:auto;font:12px var(--mono);color:var(--faint);display:flex;align-items:center;gap:7px}
.sync b{color:var(--green);font-weight:600}

.crumb{display:flex;align-items:center;gap:8px;font-size:13.5px;color:var(--dim);margin-bottom:12px;flex-wrap:wrap}
.crumb a{color:var(--blue);text-decoration:none}
.crumb b{color:var(--ink);font-weight:600}

.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(290px,1fr));gap:12px}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:15px 16px}
.card a.plain{color:inherit;text-decoration:none}
.card h3{font-size:15px;display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.card h3 a{color:inherit;text-decoration:none}
.card h3 a:hover{color:var(--orange-d)}
.card .sub{color:var(--dim);font-size:12.5px;margin-top:2px}
.dot{width:8px;height:8px;border-radius:50%;background:var(--faint);flex:none;display:inline-block}
.dot.ok{background:var(--green)} .dot.warn{background:var(--amber)} .dot.err{background:var(--red)}
.dot.roll{background:var(--amber);animation:pulse 1.2s infinite}
@keyframes pulse{0%,100%{opacity:1}50%{opacity:.35}}
.badge{font:11px var(--mono);border-radius:20px;padding:2px 9px;border:1px solid var(--line);color:var(--dim)}
.badge.auto{background:#eff8ff;border-color:#b2ddff;color:#175cd3}
.badge.manual{background:#f4f3ff;border-color:#d9d6fe;color:#6941c6}

.envs{display:flex;gap:8px;margin-top:12px;flex-wrap:wrap}
.env{flex:1;min-width:118px;background:#f8f9fa;border:1px solid var(--line);border-radius:9px;padding:8px 10px;font-size:12.5px}
.env .tag{font:10px var(--mono);letter-spacing:.8px;text-transform:uppercase;color:var(--faint)}
.env .sha{font:12px var(--mono);color:var(--ink);margin-top:3px}
.env .when{color:var(--faint);font-size:11.5px;margin-top:1px}

.actions{display:flex;gap:8px;margin-top:12px;flex-wrap:wrap}
.btn{text-align:center;padding:8px 14px;border-radius:8px;font-size:13.5px;font-weight:600;border:1px solid var(--line);background:#fff;color:var(--ink);text-decoration:none}
.btn.primary{background:var(--orange);border-color:var(--orange);color:#fff}
.btn.sm{padding:5px 10px;font-size:12.5px}

.timeline{margin-top:14px;border-top:1px dashed var(--line);padding-top:12px}
.timeline .tl-title{font:11px var(--mono);letter-spacing:.8px;text-transform:uppercase;color:var(--faint);margin-bottom:8px}
.stage{display:flex;gap:10px;align-items:baseline;padding:4px 0;color:var(--faint);font-size:13.5px}
.stage .sdot{width:14px;height:14px;border-radius:50%;border:2px solid #d4d7dd;flex:none;align-self:center}
.stage .sname{font-family:var(--mono);font-size:12.5px}
.stage .sdet{margin-left:auto;font:12px var(--mono);text-align:right}
.stage.run{color:var(--amber)} .stage.run .sdot{border-color:var(--amber);animation:pulse 1s infinite}
.stage.done{color:var(--ink)} .stage.done .sdot{border-color:var(--green);background:var(--green)}
.stage.err{color:var(--red)} .stage.err .sdot{border-color:var(--red);background:var(--red)}
.banner{margin-top:12px;padding:9px 12px;border-radius:9px;background:#ecfdf3;border:1px solid #a6e5be;color:var(--green);font-size:13.5px;font-weight:600}
.banner.err{background:#fef3f2;border-color:#fda4af;color:var(--red)}

table{width:100%;border-collapse:collapse;font-size:13.5px}
.tscroll{overflow-x:auto}
th{font:11px var(--mono);letter-spacing:.8px;text-transform:uppercase;color:var(--faint);text-align:left;padding:8px 10px;border-bottom:1px solid var(--line);white-space:nowrap}
td{padding:9px 10px;border-bottom:1px solid var(--line);color:var(--dim);vertical-align:top}
td:first-child{color:var(--ink);font-family:var(--mono);font-size:12.5px;white-space:nowrap}
td a{color:var(--blue);text-decoration:none}
td code{font:11.5px var(--mono);background:#f4f5f6;border:1px solid var(--line);border-radius:5px;padding:1px 6px;color:var(--dim)}

.cluster .meta{display:flex;gap:14px;margin-top:10px;font:12px var(--mono);color:var(--dim);flex-wrap:wrap}
.cluster .meta b{color:var(--ink);font-weight:600}
.backoff{margin-top:9px;font:12px var(--mono);color:var(--amber)}
.backoff.fresh{color:var(--faint)}

.empty{border:1px dashed var(--line);border-radius:10px;padding:26px;text-align:center;color:var(--faint);font-size:13.5px}

.field{margin-bottom:12px}
.field label{display:block;font-size:12.5px;font-weight:600;color:var(--ink);margin-bottom:4px}
.field input,.field select,.field textarea{width:100%;background:#fff;border:1px solid var(--line);border-radius:8px;color:var(--ink);font:13.5px system-ui,sans-serif;padding:8px 10px}
.field textarea{font:12.5px/1.45 var(--mono);resize:vertical}
.field input:focus,.field select:focus,.field textarea:focus{outline:2px solid var(--orange);outline-offset:-1px;border-color:var(--orange)}
.field small{display:block;color:var(--faint);font-size:11.5px;margin-top:3px}
.code-block{background:#16181d;border-radius:8px;padding:12px 14px;overflow-x:auto}
.code-block code{font:13px var(--mono);color:#d7dce3;word-break:break-all}
.logs{background:#16181d;color:#d7dce3;border-radius:8px;padding:12px 14px;overflow:auto;max-height:520px;font:12.5px/1.45 var(--mono);white-space:pre-wrap}

.add-card{border-style:dashed;display:flex;align-items:center;justify-content:center;min-height:96px;color:var(--dim);text-decoration:none;font-size:13.5px;font-weight:600;gap:6px}
.add-card:hover{border-color:var(--orange);color:var(--orange-d)}
.add-card .plus{font-size:16px}

@media (max-width:920px){
  .shell{flex-direction:column}
  aside{width:auto;flex-direction:row;align-items:center;padding:10px 12px;gap:8px;position:sticky;top:0;z-index:5}
  .brand{padding:0}
  .brand b{display:none}
  aside nav{flex-direction:row;overflow-x:auto;gap:2px;flex:1}
  aside nav a{padding:7px 10px;white-space:nowrap;font-size:13px}
  aside .bottom{display:none}
  main{padding:0 12px 48px}
}
`

// serveCSS serves the stylesheet at /assets/app.css.
func serveCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(appCSS))
}
