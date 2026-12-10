import { LoginExperience } from "../../components/login/LoginExperience";

// The login page (ADR-0172): a visual MVP — a supernova intro, then a sign-in form that checks nothing yet. It renders
// outside the console's app shell (a bare route).
export const metadata = {
  title: "Sign in · Software Factory",
};

export default function LoginPage() {
  return <LoginExperience />;
}
