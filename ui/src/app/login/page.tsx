import { LoginExperience } from "../../components/login/LoginExperience";
import { authConfig } from "../../lib/auth/config";

// The login page (ADR-0192, ADR-0220 §1): the orbital-sunrise intro, then the sign-in form. With OIDC configured the form
// starts the authorization-code + PKCE sign-in; in loopback mode it stays the single-user stub. It renders outside the
// console's app shell (a bare route).
export const metadata = {
  title: "Sign in · Software Factory",
};
export const dynamic = "force-dynamic";

export default function LoginPage() {
  return <LoginExperience authMode={authConfig().mode} />;
}
