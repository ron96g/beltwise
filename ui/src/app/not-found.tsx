import { ErrorNotice } from "../components/ErrorNotice";

// The app-level not-found page (ADR-0109 §3): a URL that names no item or resource is not an error, so it gets a plain
// view and a way back rather than Next's default page.
export default function NotFound() {
  return (
    <ErrorNotice
      title="Not found"
      message="This page does not exist. The work item or resource may have been deleted or renamed — open the list to find what you are looking for."
    />
  );
}
