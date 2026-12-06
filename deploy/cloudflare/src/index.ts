// Worker: 唯一の入口。Cloudflare エッジで TLS を終端し、/v1/* を
// freevpn-control コンテナに forwarding する。
export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);
    if (url.pathname === "/healthz") {
      return new Response(JSON.stringify({ status: "ok", via: "cloudflare-edge" }), {
        headers: { "content-type": "application/json" },
      });
    }
    if (!url.pathname.startsWith("/v1/")) {
      return new Response("not found", { status: 404 });
    }
    // コンテナインスタンスは固定名で1つ(JSONストアは単一writer前提)
    const id = env.FREEVPN_CONTROL.idFromName("primary");
    const stub = env.FREEVPN_CONTROL.get(id);
    const started = await stub.startAndWaitForPort?.(8443);
    if (started && started.ready === false) {
      return new Response("control container not ready", { status: 503 });
    }
    // エッジ→コンテナは Cloudflare 内部ネットワーク。Bearer トークンは
    // その区間も平文になり得るため、可能な限りオリジンCAでTLS終端する
    // (deploy/cloudflare/README.md の「TLS」参照)。
    const containerUrl = new URL(request.url);
    containerUrl.port = "8443";
    containerUrl.hostname = `freevpn-control.internal`;
    return stub.fetch(containerUrl.toString(), request);
  },
};

interface Env {
  FREEVPN_CONTROL: DurableObjectNamespace;
}