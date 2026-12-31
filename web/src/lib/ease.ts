import type { Transition } from "motion/react"

/** Mirrors --ease-out in index.css; built-in CSS curves feel weak in UI. */
export const EASE_OUT = [0.23, 1, 0.32, 1] as const

/** Soft observation curve for an accordion slowly pushing content. */
export const EASE_SOFT = [0.215, 0.61, 0.355, 1] as const

/** Accordion disclosure timing, shared by the panel and its chevron. */
export const DISCLOSURE_TRANSITION: Transition = {
  duration: 0.35,
  ease: EASE_SOFT,
}

/** One surface growing out of another: the trigger and its panel. */
export const MORPH: Transition = { type: "spring", duration: 0.5, bounce: 0.22 }

/** Shared-layout glides, such as a pill travelling between tabs. */
export const SPRING_LAYOUT: Transition = {
  type: "spring",
  stiffness: 360,
  damping: 32,
  mass: 0.6,
}

/** Slots trading places inside a control, such as a label and its icon. */
export const SPRING_SWAP: Transition = {
  type: "spring",
  stiffness: 460,
  damping: 30,
  mass: 0.55,
}

/** Quick press response; larger surfaces use the lighter choice scale below. */
export const SPRING_PRESS: Transition = {
  type: "spring",
  stiffness: 550,
  damping: 30,
  restSpeed: 10,
}

export const CHOICE_SCALE = 0.985
