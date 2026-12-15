const { createServer } = require('node:http');
const { readFileSync } = require('node:fs');
const page = readFileSync(__dirname + '/public/index.html');
let count = 0;
const visitors = new Set();
const update = response => response.write(`data: ${count}\n\n`);

createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/health') return res.end('ok');
  if (req.method === 'GET' && req.url === '/') {
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    return res.end(page);
  }
  if (req.method === 'GET' && req.url === '/events') {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    visitors.add(res);
    res.on('close', () => visitors.delete(res));
    return update(res);
  }
  if (req.method === 'POST' && req.url === '/tap') {
    count++;
    visitors.forEach(update);
    return res.writeHead(204).end();
  }
  res.writeHead(404).end();
}).listen(8080, '0.0.0.0');
