/** The icon of a button that makes a panel take the page, or (shrink) docks it again. */
export default function SizeIcon(props: { shrink?: boolean }) {
  return (
    <svg class="size-icon" viewBox="0 0 16 16" aria-hidden="true">
      <path d={props.shrink ? "M13.5 6.5h-4v-4M9.5 6.5 14 2M2.5 9.5h4v4M6.5 9.5 2 14" : "M10 2h4v4M14 2 9.5 6.5M6 14H2v-4M2 14l4.5-4.5"} />
    </svg>
  );
}
