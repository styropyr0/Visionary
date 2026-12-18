import { useLayoutEffect, useRef, useState, type RefObject } from "react";

/**
 * A max height that makes the page end at the bottom of its visible area:
 * what the window leaves after everything above and below the element.
 */
export function useFillHeight<T extends HTMLElement>(min = 240): [RefObject<T>, number] {
  const ref = useRef<T>(null);
  const [height, setHeight] = useState(min);

  useLayoutEffect(() => {
    const measure = () => {
      const el = ref.current;
      const page = el?.closest<HTMLElement>(".content");
      const last = page?.lastElementChild;
      if (!el || !page || !last) return;
      const box = el.getBoundingClientRect();
      const above = box.top - page.getBoundingClientRect().top + page.scrollTop;
      const below = last.getBoundingClientRect().bottom - box.bottom + (parseFloat(getComputedStyle(page).paddingBottom) || 0);
      setHeight(Math.max(min, Math.floor(page.clientHeight - above - below)));
    };
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  });

  return [ref, height];
}
