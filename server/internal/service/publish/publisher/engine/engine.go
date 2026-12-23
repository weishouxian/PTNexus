package engine

import (
	"strings"

	"github.com/pt-nexus/server/internal/service/publish/publisher"
	publishsites "github.com/pt-nexus/server/internal/service/publish/publisher/sites"
)

// Publish 按站点 code 路由到公共发布器或对应站点的特殊发布器。
// 参数/返回：input 由 workflow 统一构建；返回 PublishResult 与 error。
// 失败场景：发布器内部参数缺失、读取 torrent 失败、站点返回错误等返回 error。
// 副作用：读取本地 torrent 文件并向目标站点发起请求（由具体发布器实现）。
func Publish(input publisher.PublishInput) (publisher.PublishResult, error) {
	siteCode := strings.ToLower(strings.TrimSpace(input.SiteCode))

	// 发布前查重（dupe）统一挂载：站点是否参与由 configs/<site>.yaml 的 dupe_check 声明，
	// 因此新增站点只需写配置、不必为每个站点各写一份钩子代码。
	input = publishsites.AttachSiteDupeCheck(input)

	// 候选（offer）模式：站点设置里把该站「发种方式」选为候选时改走候选提交（无种子文件）。
	// 开关真源是数据库 sites.publish_mode（站点设置页维护），不是站点 YAML。
	if publisher.IsOfferPublishMode(input.TargetInfo) {
		switch siteCode {
		case "ttg":
			return publishsites.PublishTTGOffer(input)
		default:
			return publisher.PublishOffer(input, nil)
		}
	}

	switch siteCode {
	case "cbg":
		return publishsites.PublishCBG(input)
	case "baozi":
		return publishsites.PublishBaozi(input)
	case "audiences":
		return publishsites.PublishAudiences(input)
	case "hddolby":
		return publishsites.PublishHDDolby(input)
	case "hdkyl":
		return publishsites.PublishHDKyl(input)
	case "luckpt":
		return publishsites.PublishLuckPT(input)
	case "pterclub":
		return publishsites.PublishPTerClub(input)
	case "ptskit":
		return publishsites.PublishPTSKit(input)
	case "zhuque":
		return publishsites.PublishZhuque(input)
	case "haidan":
		return publishsites.PublishHaidan(input)
	case "rousi":
		return publishsites.PublishRousi(input)
	case "ptlgs":
		return publishsites.PublishPTLGS(input)
	case "ssd":
		return publishsites.PublishSSD(input)
	case "hdfans":
		return publishsites.PublishHdfans(input)
	case "hdvideo":
		return publishsites.PublishHDVideo(input)
	case "hdhome":
		return publishsites.PublishHDHome(input)
	case "ourbits":
		return publishsites.PublishOurBits(input)
	case "crabpt":
		return publishsites.PublishCrabPT(input)
	case "ttg":
		return publishsites.PublishTTG(input)
	case "longpt":
		return publishsites.PublishLongPT(input)
	case "xdypt":
		return publishsites.PublishXDYPT(input)
	case "yemapt":
		return publishsites.PublishYemaPT(input)
	case "tjupt":
		return publishsites.PublishTJUPT(input)
	case "52pt":
		return publishsites.PublishPT52(input)
	case "m-team", "mteam", "m_team":
		return publishsites.PublishMTeam(input)
	case "torrentccf", "tccf":
		return publishsites.PublishTCCF(input)
	case "hxpt":
		return publishsites.PublishHXPT(input)
	case "pthive":
		return publishsites.PublishPTHive(input)
	case "discfan":
		return publishsites.PublishDiscFan(input)
	case "colapt", "cola":
		return publishsites.PublishColapt(input)
	case "yzyy":
		return publishsites.PublishYzYY(input)
	default:
		return publisher.PublishPublic(input)
	}
}
