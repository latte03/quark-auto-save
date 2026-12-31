import { Radar } from "lucide-react";
import { Button } from "../../components/ui/button";
import { EmptyState } from "../../components/EmptyState";

/**
 * 搜索源未配置时的引导卡：只引导去「设置 → 搜索源」，不发任何请求，
 * 也不把未配置当成错误。
 */
export function SearchGuide({ onOpenSettings }: { onOpenSettings: () => void }) {
  return (
    <section className="overflow-hidden rounded-panel bg-panel shadow-panel">
      <EmptyState
        icon={Radar}
        title="还没有可用的搜索源"
        description="盘搜依赖下歌吧、PanSou 或 CloudSaver。到「设置 → 搜索源」启用其中一个，本地部署还可直接点「自动识别」。"
        action={
          <Button size="sm" onClick={onOpenSettings}>
            去设置搜索源
          </Button>
        }
      />
    </section>
  );
}
