// Minimal static file server for browser tests. Mirrors Cloudflare Workers
// static-assets routing: /index.html -> /, /editor -> /editor.html, and a
// 404 page for unknown paths. Serves from public/.
'use strict';

const http = require('http');
const fs = require('fs');
const path = require('path');

const ROOT = path.join(__dirname, '..', 'public');
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.txt': 'text/plain; charset=utf-8',
  '.xml': 'application/xml',
  '.ico': 'image/x-icon',
};

function resolvePath(urlPath) {
  let p = decodeURIComponent(urlPath.split('?')[0]);
  if (p === '/' || p === '') p = '/index.html';
  if (!path.extname(p)) p = p + '.html'; // /editor -> /editor.html
  return p;
}

function startServer(port = 0) {
  return new Promise((resolve) => {
    const server = http.createServer((req, res) => {
      const p = resolvePath(req.url);
      const file = path.join(ROOT, p);
      fs.readFile(file, (err, data) => {
        if (err) {
          res.writeHead(404, { 'Content-Type': 'text/html; charset=utf-8' });
          res.end(fs.readFileSync(path.join(ROOT, '404.html')));
          return;
        }
        res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
        res.end(data);
      });
    });
    server.listen(port, () => resolve(server));
  });
}

module.exports = { startServer };

if (require.main === module) {
  const port = parseInt(process.env.PORT || '4173', 10);
  startServer(port).then((server) => {
    console.log(`test server on http://127.0.0.1:${server.address().port}`);
  });
}
