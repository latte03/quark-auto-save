import type { ReactNode } from "react";
import { motion, useReducedMotion } from "motion/react";
import { DISCLOSURE_TRANSITION } from "../../lib/ease";

type DisclosureProps = {
  open: boolean;
  id?: string;
  labelledBy?: string;
  label?: string;
  className?: string;
  children: ReactNode;
};

/**
 * Keeps form state mounted while its row folds away. Height is the one layout
 * property animated here; reduced motion jumps the row and keeps a short fade.
 */
export function Disclosure({
  open,
  id,
  labelledBy,
  label,
  className,
  children,
}: DisclosureProps) {
  const reduce = useReducedMotion();
  const collapsed = {
    height: 0,
    opacity: 0,
    filter: "blur(2px)",
  };
  const expanded = {
    height: "auto",
    opacity: 1,
    filter: "blur(0px)",
    transitionEnd: { filter: "none" },
  };

  return (
    <motion.div
      id={id}
      role="region"
      aria-labelledby={labelledBy}
      aria-label={label}
      aria-hidden={!open}
      inert={!open}
      initial={collapsed}
      animate={open ? expanded : collapsed}
      transition={
        reduce
          ? {
              height: { duration: 0 },
              opacity: { duration: 0.18 },
              filter: { duration: 0.18 },
            }
          : DISCLOSURE_TRANSITION
      }
      className={className}
      style={{ overflow: "hidden" }}
    >
      {children}
    </motion.div>
  );
}
