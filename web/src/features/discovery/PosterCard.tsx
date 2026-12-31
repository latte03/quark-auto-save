import { useState } from "react";
import { Film, Loader2 } from "lucide-react";
import { cn } from "../../lib/utils";
import { scoreText } from "./model";

type PosterCardProps = {
  title: string;
  subtitle?: string;
  image?: string;
  score?: unknown;
  onSelect: () => void;
  loading?: boolean;
};

export function PosterCard({
  title,
  subtitle,
  image,
  score,
  onSelect,
  loading = false,
}: PosterCardProps) {
  const [imageFailed, setImageFailed] = useState(false);
  const scoreValue = scoreText(score);
  const showImage = Boolean(image) && !imageFailed;

  return (
    <button
      type="button"
      onClick={onSelect}
      disabled={loading}
      className="group relative min-w-0 overflow-hidden rounded-xl border border-line bg-panel text-left shadow-sm transition duration-200 hover:-translate-y-0.5 hover:border-brand/45 hover:shadow-panel focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand/40 disabled:pointer-events-none disabled:opacity-70"
    >
      <div className="aspect-[2/3] overflow-hidden bg-line-soft">
        {showImage ? (
          <img
            src={image}
            alt={title}
            loading="lazy"
            decoding="async"
            onError={() => setImageFailed(true)}
            className="h-full w-full object-cover transition duration-300 group-hover:scale-[1.03]"
          />
        ) : (
          <div className="flex h-full w-full flex-col items-center justify-center gap-2 text-subtle">
            <Film className="h-8 w-8" />
            <span className="text-[11px]">暂无封面</span>
          </div>
        )}
      </div>

      <div className="pointer-events-none absolute inset-x-0 bottom-0 bg-gradient-to-t from-black via-black/70 to-transparent px-2.5 pb-2 pt-8 text-white">
        <h3 className="line-clamp-2 text-[13px] font-medium leading-4" title={title}>
          {title}
        </h3>
        {subtitle ? (
          <p className="mt-1 truncate text-[11px] text-white/75" title={subtitle}>
            {subtitle}
          </p>
        ) : null}
      </div>

      {scoreValue ? (
        <span
          className={cn(
            "absolute left-1.5 top-1.5 rounded-md bg-black/70 px-1.5 py-0.5 font-mono text-[11px] font-semibold backdrop-blur-sm",
            Number(scoreValue) >= 7 ? "text-amber-300" : "text-white",
          )}
        >
          {scoreValue}
        </span>
      ) : null}

      {loading ? (
        <span className="absolute inset-0 flex items-center justify-center bg-black/45 text-white">
          <Loader2 className="h-5 w-5 animate-spin" />
        </span>
      ) : null}
    </button>
  );
}
