const paths = {
  review: "M4 13 6 5h12l2 8v6H4zM4 13h5l1 2h4l1-2h5",
  folder: "M3 6.5A1.5 1.5 0 0 1 4.5 5H9l2 2h8.5A1.5 1.5 0 0 1 21 8.5v9a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 17.5z",
  history: "M4 12a8 8 0 1 0 2.4-5.7M4 4v4h4M12 8v4l3 2",
  activity: "M3 12h4l3-7 4 14 3-7h4",
  models: "M7 7h10v10H7zM10 3v4M14 3v4M10 17v4M14 17v4M3 10h4M3 14h4M17 10h4M17 14h4",
  recipes: "M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z",
  config: "M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1M15 4v4M9 10v4M17 16v4",
  pause: "M9 5v14M15 5v14",
  play: "M8 5v14l11-7z",
  run: "M20 12a8 8 0 1 1-2.4-5.7M20 4v4h-4",
  undo: "M9 14 4 9l5-5M4 9h10a6 6 0 0 1 0 12h-3",
  chevron: "m9 6 6 6-6 6",
  check: "m5 12 5 5 9-10",
  x: "M6 6l12 12M18 6 6 18",
  trash: "M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3",
  arrow: "M5 12h14M13 6l6 6-6 6",
  list: "M9 6h11M9 12h11M9 18h11M4 6h.01M4 12h.01M4 18h.01",
  tree: "M5 3v13a2 2 0 0 0 2 2h4M5 7a2 2 0 0 0 2 2h4M13 6h7v5h-7zM13 15h7v5h-7z",
};

export type IconName = keyof typeof paths;

export function Icon({ name, class: cls }: { name: IconName; class?: string }) {
  return (
    <svg
      class={cls}
      viewBox="0 0 24 24"
      width="16"
      height="16"
      fill="none"
      stroke="currentColor"
      stroke-width="1.75"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <path d={paths[name]} />
    </svg>
  );
}

export function Mark({ class: cls }: { class?: string }) {
  return (
    <svg class={cls} viewBox="1.8 0 32 32" aria-hidden="true">
      <path
        fill="currentColor"
        d="M9 4H16.2V9.3A2.2 2.2 0 0 0 18.4 11.5H24V14.6L28.6 16.9L24 19.2V26A2 2 0 0 1 22 28H9A2 2 0 0 1 7 26V6A2 2 0 0 1 9 4ZM17.6 4.3L23.7 10.3H18.9A1.3 1.3 0 0 1 17.6 9Z"
      />
      <circle fill="var(--primary)" cx="19" cy="17.1" r="1.7" />
    </svg>
  );
}
