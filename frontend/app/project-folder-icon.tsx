/** Shared navigation folder, with distinct expanded and collapsed outlines. */
export function ProjectFolderIcon({ expanded }: { expanded: boolean }) {
  return <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    {expanded ? <><path d="M1.8 18V5a2 2 0 0 1 2-2h5.2l2 3h8a2 2 0 0 1 2 2v2" /><path d="M5 10h16a1 1 0 0 1 .95 1.32l-2.3 7A2 2 0 0 1 17.75 20H4a2 2 0 0 1-1.9-2.63l2-6A2 2 0 0 1 5 10Z" /></> : <path d="M3 7V5a2 2 0 0 1 2-2h4l2 3h8a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />}
  </svg>;
}
