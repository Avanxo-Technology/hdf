// The e2e project's app: answers on 8080 and says whether its Redis answers.
const http = require("http");
const net = require("net");
http.createServer((req, res) => {
  const s = net.connect(6379, process.env.REDIS_HOST);
  s.on("connect", () => { s.end(); res.end("ok redis\n"); });
  s.on("error", () => { res.statusCode = 503; res.end("no redis\n"); });
}).listen(8080);
