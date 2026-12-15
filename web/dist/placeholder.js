// Shows the live health status; the real UI replaces this page.
(async () => {
  const el = document.getElementById('health');
  try {
    const r = await fetch('/api/v1/health', { cache: 'no-store' });
    const h = await r.json();
    el.textContent = h.status === 'ok'
      ? `Healthy · version ${h.version}`
      : `Not healthy: ${(h.failing || []).join(', ')} failing. See the health report.`;
  } catch {
    el.textContent = 'Could not reach the health check.';
  }
})();
