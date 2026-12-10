export async function register(): Promise<void> {
  if (process.env.NEXT_RUNTIME === "nodejs") {
    const { ensureFirstStartSetupToken } = await import("@/lib/auth");
    try {
      ensureFirstStartSetupToken();
    } catch {
      // ignore if vault directory is read-only during static build analysis
    }
  }
}
