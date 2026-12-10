// Routes the console renders without its app shell (ADR-0192 §1): full-screen pages that are not part of the console
// (no header, navbar or assistant, and none of the shell's UI API reads).
const BARE_ROUTES = ["/login"];

export function isBareRoute(pathname: string | null | undefined): boolean {
  if (!pathname) return false;
  return BARE_ROUTES.some((r) => pathname === r || pathname.startsWith(`${r}/`));
}
