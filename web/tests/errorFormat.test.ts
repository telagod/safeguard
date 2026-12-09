import { describe, expect, it } from "bun:test";
import {
  formatHttpErrorMessage,
  looksLikeHtml,
  sanitizeToastMessage,
} from "../src/lib/errorFormat";

describe("errorFormat", () => {
  it("sanitizes Cloudflare 524 raw HTML error page into concise Chinese timeout message", () => {
    const cf524Html = `<!DOCTYPE html>
<html class="no-js" lang="en-US">
<head>
<title>go.v0.edu.kg | 524: A timeout occurred</title>
</head>
<body>
<div id="cf-wrapper">
  <span id="cf-footer-item-ip">Your IP: <button id="cf-footer-ip-reveal">Click to reveal</button></span>
  <a href="https://www.cloudflare.com/5xx-error-landing?utm_source=errorcode_524&#38;utm_campaign=go.v0.edu.kg">Cloudflare</a>
  <script>(function(){function d(){var a=document;a.getElementById("cf-footer-item-ip").classList.remove("hidden");}})();</script>
</div>
</body>
</html>`;

    expect(looksLikeHtml(cf524Html)).toBe(true);
    expect(formatHttpErrorMessage(524, cf524Html, null, "text/html")).toBe(
      "请求超时（HTTP 524：源站响应超过网关 100 秒上限），后台可能仍在处理，请稍后刷新查看"
    );
    expect(sanitizeToastMessage(cf524Html)).toBe(
      "请求超时（Cloudflare 524：源站响应超过网关 100 秒上限），后台可能仍在处理，请稍后刷新查看"
    );
  });

  it("handles Cloudflare 502 HTML page cleanly", () => {
    const cf502Html = `<!DOCTYPE html><html><head><title>go.v0.edu.kg | 502: Bad gateway</title></head><body><div class="cf-error-details">Bad gateway</div></body></html>`;
    expect(formatHttpErrorMessage(502, cf502Html, null, "text/html")).toBe(
      "网关错误（HTTP 502：后端服务可能正在重启或暂时不可达），请稍后重试"
    );
    expect(sanitizeToastMessage(cf502Html)).toBe(
      "网关错误（HTTP 502：后端服务可能正在重启或暂时不可达），请稍后重试"
    );
  });

  it("sanitizes JSON error strings that wrap upstream HTML pages", () => {
    const wrapped502 = {
      error:
        "<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1><script>alert(1)</script></body></html>",
    };
    const msg502 = formatHttpErrorMessage(
      500,
      JSON.stringify(wrapped502),
      wrapped502,
      "application/json"
    );
    expect(msg502).not.toContain("<script>");
    expect(msg502).not.toContain("<html>");
    expect(msg502).toContain("HTTP 502");

    const wrappedGeneric = {
      error:
        "<!doctype html><html><head><title>Upstream Error Page</title></head><body><script>evil()</script><p>Something failed</p></body></html>",
    };
    const msgGeneric = formatHttpErrorMessage(
      500,
      JSON.stringify(wrappedGeneric),
      wrappedGeneric,
      "application/json"
    );
    expect(msgGeneric).toBe("Upstream Error Page");
  });

  it("preserves concise JSON error messages and truncates overly long plain text", () => {
    expect(
      formatHttpErrorMessage(400, '{"error":"finding not found"}', { error: "finding not found" })
    ).toBe("finding not found");

    const longText = "A".repeat(300);
    const truncated = sanitizeToastMessage(longText, 240);
    expect(truncated.length).toBe(240);
    expect(truncated.endsWith("…")).toBe(true);
  });
});
