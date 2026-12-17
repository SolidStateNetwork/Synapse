// Synthetic responses are confined to the explicitly named browser fixture view.
import assert from "node:assert/strict";

export async function installUptimeFixture(h) {
  await h.page.route("**/api/v2/status/pages/operations/snapshot", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    const component = body.snapshot.components.find((c) => c.uptime?.length);
    assert.ok(component, "real API response must include health uptime buckets");
    component.name = "Synthetic uptime fixture (not live observations)";
    component.uptime = Array.from({ length: 30 }, (_, i) => ({
      date: new Date(Date.UTC(2026, 10, i + 1)).toISOString().slice(0, 10),
      ratio: [null, 0, 0.875, 1][i % 4],
    }));
    component.uptime_30d = 0.625;
    body.snapshot.content_hash = "synthetic fixture";
    await route.fulfill({ response, json: body });
  });
}

export async function checkUptime(h, fixture) {
  if (fixture) {
    await h.page.getByText("Synthetic uptime fixture (not live observations)").waitFor();
  }
  const uptime = h.page.locator(".syn-uptime");
  await uptime.waitFor();
  assert.equal(await uptime.count(), 1, "only the health component gets uptime");
  assert.equal(await uptime.locator(".syn-uptime-day").count(), 30);
  assert.equal(await uptime.locator("time").count(), 30);
  if (fixture) {
    for (const tone of ["unknown", "down", "partial", "up"]) {
      assert.ok(await uptime.locator(`.syn-uptime-${tone}`).count(), `missing ${tone}`);
    }
    assert.match(await uptime.innerText(), /62[.,]5/);
    const summary = uptime.locator("summary");
    await summary.focus();
    await h.page.keyboard.press("Enter");
    assert.equal(await uptime.locator("details").getAttribute("open"), "");
    assert.match(await uptime.locator("ul").innerText(), /87[.,]5/);
    assert.match(await uptime.locator("ul").innerText(), /100/);
  } else {
    assert.equal(await uptime.locator(".syn-uptime-unknown").count(), 30);
    assert.ok((await uptime.innerText()).includes(h.t("status.uptime_unknown")));
  }
}
