package siteprofile

import "strings"

// builtinLevelSpec 描述「站点抓不到等级表」时内置的一行等级。
type builtinLevelSpec struct {
	Name         string
	Requirements string
	Privileges   string
	// KeepAlive 标记该级是否为保号线（站点没有「永远保留账号」表述时保持 false）。
	KeepAlive bool
	// Special 标记隐藏等级（VIP / 工作组 / 管理组）：前端只在「当前角色正好是这一级」时显示。
	Special bool
}

// qingwapLevelSpecs 是 青蛙（qingwapt / www.qingwapt.com）的等级体系。
//
// 为什么要内置：该站的 faq.php 已 302 到 wiki.qingwapt.org/faq/…，正文是 Nuxt 的
// 内容数据库（doc body 里等级名只有 `["user-level",{"level":"power"}]` 这类英文键，
// 中文名与门槛由前端组件渲染），因此 FAQ 抓取既拿不到中文等级名也拿不到门槛，
// 之前只能回落到 NexusPHP 内置 10 级标准表，等级、升级条件、保号全都不对。
// 门槛原文由用户 2026-11-27 提供（青蛙 Wiki「不同的用户等级代表了什么含义？」），
// 权限列由用户 2026-11-28 补齐（同一页的等级权限表）。
//
// 保号：权限里写明「veteran 及以上用户会永远保留账号」，因此保号线落在 Veteran User。
// （注意别与「封存账号后不会被删除」的封存豁免混为一谈，后者不是保号。）
var qingwapLevelSpecs = []builtinLevelSpec{
	{
		Name: "Peasant(青蛙卵)",
		Requirements: "当以下情况时将被自动降至本级：已下载超过 10GB 且分享率小于 0.2；" +
			"已下载超过 50GB 且分享率小于 0.3；已下载超过 100GB 且分享率小于 0.4；" +
			"已下载超过 200GB 且分享率小于 0.6；已下载超过 400GB 且分享率小于 0.6。" +
			"若不尽快改善分享率，你的账号将在一段时间后被禁用。",
		Privileges: "因为分享率过低而被降级的用户。如果不在一定时间内提升分享率，账号会被禁用。",
	},
	{
		Name:         "User(蝌蚪)",
		Requirements: "若你未能达成其他任何用户组的条件，则会变成此用户组。",
		Privileges:   "新用户的默认级别。",
	},
	{
		Name: "Power User(幼蛙)",
		Requirements: "必须注册已至少 35 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 50 个，做种积分大于 40000。 " +
			"条件B-传火蛙：下载至少 150G，分享率小于 4.0，并且做种积分大于 40000。",
		Privileges: "得到 1 个邀请名额；拥有网站基本权限，请自行探索。",
	},
	{
		Name: "Elite User(成蛙)",
		Requirements: "必须注册已至少 112 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 120 个，做种积分大于 70000。 " +
			"条件B-传火蛙：下载至少 300G，分享率小于 4.5，并且做种积分大于 80000。",
		Privileges: "得到 2 个邀请名额；封存账号后不会被删除。",
	},
	{
		Name: "Crazy User(妙蛙种子)",
		Requirements: "必须注册已至少 175 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 200 个，做种积分大于 90000。 " +
			"条件B-传火蛙：下载至少 1024G，分享率小于 5.0，并且做种积分大于 160000。",
		Privileges: "得到 3 个邀请名额；可以在做种/下载/发布的时候选择匿名模式。",
	},
	{
		Name: "Insane User(妙蛙草)",
		Requirements: "必须注册已至少 252 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 300 个，做种积分大于 150000。 " +
			"条件B-传火蛙：下载至少 2048G，分享率小于 5.5，并且做种积分大于 320000。",
		Privileges: "得到 3 个邀请名额；可以查看普通日志。",
	},
	{
		Name: "Veteran User(妙蛙花)",
		Requirements: "必须注册已至少 364 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 500 个，做种积分大于 200000。 " +
			"条件B-传火蛙：下载至少 4096G，分享率小于 6.0，并且做种积分大于 640000。",
		Privileges: "得到 4 个邀请名额；可以查看其它用户的评论、帖子历史。Veteran 及以上用户会永远保留账号。",
		KeepAlive:  true,
	},
	{
		Name: "Extreme User(mega妙蛙花)",
		Requirements: "必须注册已至少 420 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 650 个，做种积分大于 280000。 " +
			"条件B-传火蛙：下载至少 8192G，分享率小于 6.5，并且做种积分大于 1280000。",
		Privileges: "得到 4 个邀请名额；可以更新过期的外部信息。",
	},
	{
		Name: "Ultimate User(极巨化妙蛙花)",
		Requirements: "必须注册已至少 700 天，分享率在 1.0 以上，并满足以下任意 1 个条件：" +
			"条件A-偷天蛙：发种大于 800 个，做种积分大于 400000。 " +
			"条件B-传火蛙：下载至少 16384G，分享率小于 7.0，并且做种积分大于 2560000。",
		Privileges: "得到 5 个邀请名额。",
	},
	{
		Name:         "SVIP(闪光妙蛙花)",
		Requirements: "已绝版，无法以任何方式获取。",
	},
	{
		Name:         "VIP(贵宾)",
		Requirements: "可通过向公益组织捐赠，或者用蝌蚪兑换获取；到期后会降级至对应等级。",
	},
	{
		Name:         "Retiree(养老族)",
		Requirements: "工作组退休待遇，由管理员授予。",
	},
	{
		Name:         "Uploader(发布员)",
		Requirements: "论坛提交工作组申请，由管理员审批之后分配。",
	},
	{
		Name:         "Moderator(总版主)",
		Requirements: "如果条件满足，我们会主动联系。",
	},
}

// myptLevelSpecs 是 我的PT（mypt / cc.mypt.cc）的等级体系。
//
// 为什么要内置：该站的 faq.php 解析不出等级表（抓下来只能回落到 NexusPHP 标准 10 级，
// 门槛还是「做种积分 14888」那套通用值），而站点实际门槛与权限以用户 2026-11-28
// 提供的「我的PT 等级规则」为准（做种积分 40000 起、Veteran 及以上永远保留账号）。
//
// 与标准表的差别：Elite 起分享率门槛与标准一致，但做种积分从 40000 起逐级翻倍；
// 权限列按站点原文补齐（邀请名额数、可查看资源库、Extreme 论坛等）。
//
// 保号：权限里写明「Veteran User 及以上用户会永远保留账号」，保号线落在 Veteran User。
var myptLevelSpecs = []builtinLevelSpec{
	{
		Name: "Peasant",
		Requirements: "当以下情况时将被自动降至本级：已下载超过 50GB 且分享率低于 0.4；" +
			"已下载超过 100GB 且分享率低于 0.5；已下载超过 200GB 且分享率低于 0.6；" +
			"已下载超过 400GB 且分享率低于 0.7；已下载超过 800GB 且分享率低于 0.8。" +
			"被降级的用户有 30 天时间提升分享率，否则会被踢。",
		Privileges: "不能发表趣味盒内容；不能申请友情链接；不能上传字幕。",
	},
	{
		Name:         "User",
		Requirements: "新用户的默认级别。",
		Privileges:   "只能在每周六中午 12 点至每周日晚上 11 点 59 分发布种子。",
	},
	{
		Name: "Power User",
		Requirements: "注册时间大于 4 周，做种积分大于 40000，下载量大于 50 GB，分享率大于 1.05。" +
			"注意，分享率低于 0.95 会自动降级。",
		Privileges: "得到 1 个邀请名额；可以直接发布种子；可以查看 NFO 文档；可以查看用户列表；" +
			"可以请求续种；可以发送邀请；可以查看排行榜；可以查看其它用户的种子历史；" +
			"可以删除自己上传的字幕；可以查看资源库。",
	},
	{
		Name: "Elite User",
		Requirements: "注册时间大于 8 周，做种积分大于 80000，下载量大于 120 GB，分享率大于 1.55。" +
			"注意，分享率低于 1.45 会自动降级。",
		Privileges: "得到 2 个邀请名额；Elite User 及以上用户封存账号后不会被删除。",
	},
	{
		Name: "Crazy User",
		Requirements: "注册时间大于 15 周，做种积分大于 150000，下载量大于 300 GB，分享率大于 2.05。" +
			"注意，分享率低于 1.95 会自动降级。",
		Privileges: "得到 3 个邀请名额；可以在做种/下载/发布的时候选择匿名模式。",
	},
	{
		Name: "Insane User",
		Requirements: "注册时间大于 25 周，做种积分大于 250000，下载量大于 500 GB，分享率大于 2.55。" +
			"注意，分享率低于 2.45 会自动降级。",
		Privileges: "得到 4 个邀请名额；可以查看普通日志。",
	},
	{
		Name: "Veteran User",
		Requirements: "注册时间大于 40 周，做种积分大于 400000，下载量大于 750 GB，分享率大于 3.05。" +
			"注意，分享率低于 2.95 会自动降级。",
		Privileges: "得到 5 个邀请名额；可以查看其它用户的评论、帖子历史。Veteran User 及以上用户会永远保留账号。",
		KeepAlive:  true,
	},
	{
		Name: "Extreme User",
		Requirements: "注册时间大于 60 周，做种积分大于 600000，下载量大于 1024 GB，分享率大于 3.55。" +
			"注意，分享率低于 3.45 会自动降级。",
		Privileges: "得到 6 个邀请名额；可以更新过期的外部信息；可以查看 Extreme User 论坛。",
	},
	{
		Name: "Ultimate User",
		Requirements: "注册时间大于 80 周，做种积分大于 800000，下载量大于 1536 GB，分享率大于 4.05。" +
			"注意，分享率低于 3.95 会自动降级。",
		Privileges: "得到 8 个邀请名额。",
	},
	{
		Name: "Nexus Master",
		Requirements: "注册时间大于 100 周，做种积分大于 1000000，下载量大于 3072 GB，分享率大于 4.55。" +
			"注意，分享率低于 4.45 会自动降级。",
		Privileges: "得到 10 个邀请名额。",
	},
	{
		Name:         "Star",
		Requirements: "只需捐款，详见站点说明。",
		Privileges:   "为网站捐款的主。",
	},
	{
		Name:         "贵宾(VIP)",
		Requirements: "由管理员仔细斟酌后分配给他们认为对于站点某方面有特殊贡献的用户（任何索取贵宾等级的要求将被自动无视）。",
		Privileges:   "和 Nexus Master 拥有相同权限并被认为是精英成员。免除自动降级。",
	},
	{
		Name:         "其它",
		Requirements: "用户使用魔力值兑换，或由管理员仔细斟酌后授权。",
		Privileges:   "自定义等级。",
	},
	{
		Name:         "养老族(Retiree)",
		Requirements: "由管理员授予。",
		Privileges:   "退休后的管理组成员。",
	},
	{
		Name:         "发布员(Uploader)",
		Requirements: "由管理员分配（参见「发布」部分）。",
		Privileges:   "专注的发布者。免除自动降级；可以查看匿名用户的真实身份。",
	},
	{
		Name:         "总版主(Moderator)",
		Requirements: "无需多问，我们会找到你的！",
		Privileges: "可以查看管理组信箱、举报信箱；管理趣味盒内容、投票内容；可以编辑或删除任何发布的种子；" +
			"可以管理候选；可以管理论坛帖子、用户评论；可以查看机密日志；可以删除任何字幕；" +
			"可以管理日志中的代码、史册；可以查看用户的邀请记录；可以管理用户帐号的一般信息。",
	},
	{
		Name:         "管理员(Administrator)",
		Requirements: "由站点管理团队任命。",
		Privileges:   "除了不能改变站点设定、管理捐赠外，可以做任何事。",
	},
	{
		Name:         "维护开发员(Sysop)",
		Requirements: "由站点管理团队任命。",
		Privileges:   "网站开发/维护人员，可以改变站点设定，不能管理捐赠。",
	},
	{
		Name:         "主管(Staff Leader)",
		Requirements: "由站点管理团队任命。",
		Privileges:   "网站主管，可以做任何事。",
	},
}

// zhuqueLevelSpecs 是 朱雀（zhuque）的等级体系。
//
// 为什么要内置：朱雀是自研接口站，`/api/user/getInfo` 只返回当前等级名（如「真仙」），
// 没有任何等级体系接口，之前只能沿用一个「仅同步当前等级」的占位行，等级阶梯和升级进度全空。
// 门槛原文由用户 2026-11-27 提供（站点规则页：筑基 → 结丹 → 元婴 → 出窍 → 炼虚 → 合体 → 大乘 → 真仙）。
//
// 保号：站点规则里「分享率低于 X 自动降级」是降级规则，没有「永远保留账号」的表述，
// 因此全部 KeepAlive=false。
var zhuqueLevelSpecs = []builtinLevelSpec{
	{
		Name:         "筑基",
		Requirements: "欢迎进入朱雀。",
	},
	{
		Name:         "结丹",
		Requirements: "注册时间大于 5 周，下载量大于 10 GiB，且分享率大于 2；如果你的分享率低于 1.95，你将自动降级。",
	},
	{
		Name:         "元婴",
		Requirements: "注册时间大于 10 周，下载量大于 25 GiB，且分享率大于 2；如果你的分享率低于 1.95，你将自动降级。",
	},
	{
		Name:         "出窍",
		Requirements: "注册时间大于 15 周，下载量大于 50 GiB，且分享率大于 2；如果你的分享率低于 1.95，你将自动降级。",
	},
	{
		Name:         "炼虚",
		Requirements: "注册时间大于 20 周，下载量大于 100 GiB，且分享率大于 2；如果你的分享率低于 1.95，你将自动降级。",
	},
	{
		Name:         "合体",
		Requirements: "注册时间大于 25 周，下载量大于 200 GiB，且分享率大于 4；如果你的分享率低于 3.95，你将自动降级。",
	},
	{
		Name:         "大乘",
		Requirements: "注册时间大于 30 周，下载量大于 300 GiB，且分享率大于 6；如果你的分享率低于 5.95，你将自动降级。",
	},
	{
		Name:         "真仙",
		Requirements: "注册时间大于 35 周，下载量大于 400 GiB，且分享率大于 8；如果你的分享率低于 7.95，你将自动降级。",
	},
}

// yemaptLevelSpecs 是 YemaPT（yemapt）的等级体系。
//
// 为什么要内置：YemaPT 的接口只给一个裸数字（`level: 2`），站点里也没有等级名，
// 之前只能补一条「Level 2」的占位行，等级阶梯与升级进度全空。门槛写在站点规则页，
// 由用户 2026-11-27 提供（level 0 ~ level 11）。
//
// level 0 / level 1 写的是「被降级」的条件（低分享率惩罚），按青蛙同口径加上
// 「当以下情况时将被自动降至本级」前缀，让前端识别成降级规则、只展示原文，
// 不会把「分享率低于 0.6」解析成虚假的升级进度。
//
// 保号：站点没有任何「永远保留账号」的表述，因此全部 KeepAlive=false。
var yemaptLevelSpecs = []builtinLevelSpec{
	{
		Name:         "Level 0",
		Requirements: "当以下情况时将被自动降至本级：下载量超过 10 GB，且分享率（上传量/下载量）低于 0.3。",
	},
	{
		Name: "Level 1",
		Requirements: "新注册后默认为本级。当以下情况时将被自动降至本级：" +
			"下载量超过 10 GB 且分享率低于 0.6；下载量超过 50 GB 且分享率低于 0.7；" +
			"下载量超过 100 GB 且分享率低于 0.8；下载量超过 200 GB 且分享率低于 0.9；" +
			"下载量超过 500 GB 且分享率低于 1.0。",
	},
	{
		Name:         "Level 2",
		Requirements: "不符合其他规则时，默认为本级。",
	},
	{
		Name:         "Level 3",
		Requirements: "下载量大于 100 GB，分享率大于 1。",
	},
	{
		Name:         "Level 4",
		Requirements: "下载量大于 200 GB，分享率大于 2，注册超过 30 天，且月均下载量超过 5 GB。",
	},
	{
		Name:         "Level 5",
		Requirements: "下载量大于 400 GB，分享率大于 3，注册超过 60 天，且月均下载量超过 10 GB。",
	},
	{
		Name:         "Level 6",
		Requirements: "下载量大于 500 GB，分享率大于 4，注册超过 90 天，且月均下载量超过 15 GB。",
	},
	{
		Name:         "Level 7",
		Requirements: "下载量大于 800 GB，分享率大于 5，注册超过 120 天，且月均下载量超过 20 GB。",
	},
	{
		Name:         "Level 8",
		Requirements: "下载量大于 1000 GB，分享率大于 6，注册超过 150 天，且月均下载量超过 25 GB。",
	},
	{
		Name:         "Level 9",
		Requirements: "下载量大于 2000 GB，分享率大于 7，注册超过 180 天，且月均下载量超过 50 GB。",
	},
	{
		Name:         "Level 10",
		Requirements: "下载量大于 2500 GB，分享率大于 8，注册超过 210 天，且月均下载量超过 60 GB。",
	},
	{
		Name:         "Level 11",
		Requirements: "下载量大于 3000 GB，分享率大于 9，注册超过 240 天，且月均下载量超过 70 GB。",
	},
}

// colaptLevelSpecs 是 可乐（colapt / www.colapt.com）的「罐子」等级体系。
//
// 为什么要内置：可乐是自研接口站，`/api/v1/me` 只给当前等级名（如「经典罐」），
// 没有任何等级体系接口，之前只能给一条「仅同步当前等级」的占位行。
// 规则由用户 2026-11-28 提供（站点等级页：迷你罐 → 可乐大亨共 7 级）。
//
// 该站的门槛维度与 NexusPHP 不同：没有下载量/做种积分，考的是**上传量 + 注册天数 +
// 分享率 + 完成次数**，另外每级还有「未登录降级」天数、「分享率保护线」与「升级消耗
// （魔力 + 做种积分）」。前四项写进 requirements 由前端解析，其余只作原文展示
// （写成「分享率保护线 0.8」而不是「分享率低于 0.8」，避免被前端当成升级门槛/反向指标）。
//
// 保号：第 7 级「可乐大亨」标注「保号」，其余级别都没有永久保留表述。
var colaptLevelSpecs = []builtinLevelSpec{
	{
		Name:         "迷你罐",
		Requirements: "上传量 0 B，注册 0 天，分享率 1，完成次数 0；未登录 60 天后停用。",
	},
	{
		Name: "经典罐",
		Requirements: "上传量 50 GiB，注册 7 天，分享率 1，完成次数 5；分享率保护线 0.8；" +
			"升级消耗 22000 魔力 + 35 做种积分；未登录 45 天后停用。",
	},
	{
		Name: "玻璃瓶",
		Requirements: "上传量 200 GiB，注册 30 天，分享率 1.2，完成次数 20；分享率保护线 0.96；" +
			"升级消耗 93000 魔力 + 115 做种积分；未登录 60 天后停用。",
	},
	{
		Name: "分享装",
		Requirements: "上传量 1 TiB，注册 90 天，分享率 1.5，完成次数 50；分享率保护线 1.2；" +
			"升级消耗 272000 魔力 + 300 做种积分；未登录 90 天后停用。",
	},
	{
		Name: "家庭装",
		Requirements: "上传量 5 TiB，注册 180 天，分享率 2，完成次数 100；分享率保护线 1.6；" +
			"升级消耗 433000 魔力 + 450 做种积分；未登录 120 天后停用。",
	},
	{
		Name: "可乐收藏家",
		Requirements: "上传量 20 TiB，注册 365 天，分享率 2.5，完成次数 300；分享率保护线 2；" +
			"升级消耗 923000 魔力 + 925 做种积分；未登录 180 天后停用。",
	},
	{
		Name: "可乐大亨",
		Requirements: "上传量 50 TiB，注册 730 天，分享率 3，完成次数 1000；分享率保护线 2.4；" +
			"升级消耗 1865000 魔力 + 1825 做种积分。",
		KeepAlive: true,
	},
}

// sunnyLevelSpecs 是 Sunny（sunnypt.top）的等级体系。
//
// 为什么要内置：Sunny 是 Next.js 前端 + 独立 API 子域的站点，网页侧全是 SPA 路由
// （userdetails.php / faq.php / classes.php 全是 404），接口 `/api/v1/user/details/info`
// 只返回 `class` 这个编号（0~16，NexusPHP 枚举），没有任何等级名/门槛/权限字段，
// 也没有等级表接口（classes 相关路径全是 404）。不内置就只有一条「仅同步当前等级」的占位行。
// 规则由用户 2026-11-28 提供（站点「等级规则」页原文）。
//
// ⚠️ 这套门槛不是 NexusPHP 标准表：做种积分 40000 起、注册周数 15/25/40/60/80/100、
// 下载量 50/120/300/500/750/1024/1536/3072 GB，与标准值（14888 起、8/15/25/40/60/80/100 周）
// 完全不同 —— 别拿内置标准表套。
//
// 只内置 0~9 这 10 级：站点还有 10 VIP(天龙人) / 11 Retiree(隐世豪杰) / 12 Uploader(CP0) /
// 13 Moderator(本部中将) / 14 Administrator(海军大将) / 15 Sysop / 16 Staff Leader 这些
// 工作组等级，用户没有提供它们的规则，而且这类等级在弹窗里本来就要按工作组隐藏，
// 写进内置表只会让「CP0 / 海军大将」这类别名绕开隐藏名单显示出来。
//
// 保号：站点规则里只有「Elite User 及以上用户封存账号后不会被删除」，那是封存豁免，
// 没有「永远保留账号」的表述，因此全部 KeepAlive=false（与 NexusPHP 同口径）。
var sunnyLevelSpecs = []builtinLevelSpec{
	{
		Name: "Peasant（漂泊之人）",
		Requirements: "当以下情况时将被自动降至本级：下载量超过 50 GB 且分享率低于 0.4；" +
			"下载量超过 100 GB 且分享率低于 0.5；下载量超过 200 GB 且分享率低于 0.6；" +
			"下载量超过 400 GB 且分享率低于 0.7；下载量超过 800 GB 且分享率低于 0.8。" +
			"被降级的用户有 30 天时间提升分享率，否则会被踢出。",
		Privileges: "被降级的用户，他们有 30 天时间来提升分享率，否则他们会被踢。",
	},
	{
		Name:         "User（海贼新人）",
		Requirements: "新用户的默认级别（未达成任何升级条件时停留在本级）。",
		Privileges:   "只能在每周六中午 12 点至每周日晚上 11 点 59 分发布种子。",
	},
	{
		Name:         "Power User（船团精英）",
		Requirements: "注册时间大于 4 周，下载量大于 50 GB，分享率大于 1.05，且做种积分大于 40000",
		Privileges:   "得到一个邀请名额；可以查看排行榜。",
	},
	{
		Name:         "Elite User（海贼船长）",
		Requirements: "注册时间大于 8 周，下载量大于 120 GB，分享率大于 1.55，且做种积分大于 80000",
		Privileges:   "Elite User 及以上用户封存账号后不会被删除。",
	},
	{
		Name:         "Crazy User（过亿海贼）",
		Requirements: "注册时间大于 15 周，下载量大于 300 GB，分享率大于 2.05，且做种积分大于 150000",
		Privileges:   "得到两个邀请名额；可以在做种/下载/发布的时候选择匿名模式。",
	},
	{
		Name:         "Insane User（超新星）",
		Requirements: "注册时间大于 25 周，下载量大于 500 GB，分享率大于 2.55，且做种积分大于 250000",
		Privileges:   "可以查看普通日志。",
	},
	{
		Name:         "Veteran User（王下七武海）",
		Requirements: "注册时间大于 40 周，下载量大于 750 GB，分享率大于 3.05，且做种积分大于 400000",
		Privileges:   "得到三个邀请名额；可以查看其它用户的评论、帖子历史。",
	},
	{
		Name:         "Extreme User（海上皇帝）",
		Requirements: "注册时间大于 60 周，下载量大于 1024 GB，分享率大于 3.55，且做种积分大于 600000",
		Privileges:   "可以更新过期的外部信息；可以查看 Extreme User 论坛。",
	},
	{
		Name:         "Ultimate User（海贼王）",
		Requirements: "注册时间大于 80 周，下载量大于 1536 GB，分享率大于 4.05，且做种积分大于 800000",
		Privileges:   "得到五个邀请名额。",
	},
	{
		Name:         "Nexus Master（传说海贼）",
		Requirements: "注册时间大于 100 周，下载量大于 3072 GB，分享率大于 4.55，且做种积分大于 1000000",
		Privileges:   "得到十个邀请名额。",
	},
}

// ptfansRequirementSpecs 是 PTFans（ptfans.cc）的升级门槛。
//
// 为什么要内置：PTFans 的 FAQ 等级表（17 级，含 VIP/发布员/版主等）能正常解析出等级名与权限，
// 但「提升和降级又是怎样被执行的呢？」那一段正文只有一句
// 「看置顶种子链接PU升级计划相关说明，details.php?id=68」——真正的门槛贴在那条种子的简介里
// （站点后台「等级别名 + 注册时间/做种积分/下载量/分享率」的设置截图），页面没有任何可解析文本。
// 于是 17 个等级全解析出来了，requirements 却全空，等级弹窗只剩等级名、看不到升级进度。
// 数值由用户 2026-11-27 提供（PU 升级计划：Power User → Nexus Master 八级）。
//
// 与 NexusPHP 标准值的差别：分享率门槛与本级一致，但做种积分（40000/80000/…/1000000）
// 与下载量（50/120/300/500/750/1024/1536/3072 GB）都是站点自己调高的，
// 不能沿用内置标准表的 14888/29888/… 与 1024GB 那一套。
//
// 保号：站点 FAQ 写明「Veteran User 及以上用户会永远保留账号」，
// 由 markKeepAliveLevelsFromRows 从 FAQ 权限列解析，这里不覆盖。
var ptfansRequirementSpecs = []builtinLevelSpec{
	{Name: "Power User", Requirements: "注册时间大于 4 周，做种积分大于 40000，下载量大于 50 GB，且分享率大于 1.05"},
	{Name: "Elite User", Requirements: "注册时间大于 8 周，做种积分大于 80000，下载量大于 120 GB，且分享率大于 1.55"},
	{Name: "Crazy User", Requirements: "注册时间大于 15 周，做种积分大于 150000，下载量大于 300 GB，且分享率大于 2.05"},
	{Name: "Insane User", Requirements: "注册时间大于 25 周，做种积分大于 250000，下载量大于 500 GB，且分享率大于 2.55"},
	{Name: "Veteran User", Requirements: "注册时间大于 40 周，做种积分大于 400000，下载量大于 750 GB，且分享率大于 3.05"},
	{Name: "Extreme User", Requirements: "注册时间大于 60 周，做种积分大于 600000，下载量大于 1024 GB，且分享率大于 3.55"},
	{Name: "Ultimate User", Requirements: "注册时间大于 80 周，做种积分大于 800000，下载量大于 1536 GB，且分享率大于 4.05"},
	{Name: "Nexus Master", Requirements: "注册时间大于 100 周，做种积分大于 1000000，下载量大于 3072 GB，且分享率大于 4.55"},
}

// agsvRequirementSpecs 是 末日（agsv / pt.agsvpt.cn）的升级门槛。
//
// 为什么要内置：末日的 faq.php 里「提升和降级」还是 NexusPHP 的老文案（「必须注册至少 4 周，
// 并且下载至少 50G，分享率大于 1.05」），而站点实际生效的是自定义的「熊」等级体系 ——
// 门槛里加了做种积分、注册周数与分享率整体调高，等级还带别名（User 小熊 / Power User 北冰珍珠熊 /
// Elite User 深渊蔚蓝熊 / Crazy User 翡翠森林熊 / Insane User 神秘紫晶熊 / Veteran User 寒冰白金熊 /
// Extreme User 皇家金辉熊 / Ultimate User 永恒铂金熊 / Nexus Master 钻石之冠北极熊）。
// 这套配置只出现在站点后台的等级设置里，faq.php / rules.php 都抓不到（两页都没有「做种积分」「等级别名」），
// 不加内置值就会一直显示老文案，等级弹窗的进度全按 NexusPHP 默认值算，做出错误的达成判断。
// 数值由用户 2026-11-27 提供（末日 等级规则）。
//
// ⚠️ 与 NexusPHP 标准规则的差别（别拿标准表套）：
//   - Power User 没有注册周数要求，只考做种积分 40000 / 下载量 50GB / 分享率 1.05；
//   - 注册周数 8/12/20/28/40/52/70（标准是 8/15/25/40/60/80/100）；
//   - 做种积分 40000/80000/150000/400000/800000/1200000/2000000/3000000（标准表是 14888 起）；
//   - 分享率 1.05/1.55/2.05/2.55/4.05/5.05/6.05/7.05（Veteran 起就跳到 4.05）。
//
// 保号：站点 FAQ 写明「Veteran User 及以上用户会永远保留账号」，由 FAQ 权限列解析，这里不覆盖。
var agsvRequirementSpecs = []builtinLevelSpec{
	{Name: "Power User", Requirements: "做种积分大于 40000，下载量大于 50 GB，且分享率大于 1.05"},
	{Name: "Elite User", Requirements: "注册时间大于 8 周，做种积分大于 80000，下载量大于 120 GB，且分享率大于 1.55"},
	{Name: "Crazy User", Requirements: "注册时间大于 12 周，做种积分大于 150000，下载量大于 300 GB，且分享率大于 2.05"},
	{Name: "Insane User", Requirements: "注册时间大于 20 周，做种积分大于 400000，下载量大于 500 GB，且分享率大于 2.55"},
	{Name: "Veteran User", Requirements: "注册时间大于 28 周，做种积分大于 800000，下载量大于 750 GB，且分享率大于 4.05"},
	{Name: "Extreme User", Requirements: "注册时间大于 40 周，做种积分大于 1200000，下载量大于 1024 GB，且分享率大于 5.05"},
	{Name: "Ultimate User", Requirements: "注册时间大于 52 周，做种积分大于 2000000，下载量大于 1536 GB，且分享率大于 6.05"},
	{Name: "Nexus Master", Requirements: "注册时间大于 70 周，做种积分大于 3000000，下载量大于 3072 GB，且分享率大于 7.05"},
}

// hddolbyRequirementSpecs 是 杜比（hddolby）的升级门槛。
//
// 为什么要内置：杜比的 faq.php 里门槛是「必须注册至少16周 … 种积分大于380000积分」这套旧值，
// 与站点当前生效的规则不一致（做种积分被整体抬高、Veteran 起的注册周数也拉长了，
// 例如 Veteran 16→20 周 / Extreme 20→28 周 / Ultimate 24→40 周 / Nexus Master 48→56 周）。
// 另外 FAQ 把「做种积分」写成「种积分」（少了「做」字），前端指标正则匹配不到，
// 弹窗里会少掉最关键的一项门槛。数值由用户 2026-11-27 提供（杜比 等级规则表）。
//
// 降级分享率（1.9/2.4/2.9/3.4/3.9/4.4/4.9/5.4）是降级线，不算升级门槛，不写进 requirements。
//
// 保号：站点写明「Extreme User 及以上等级用户会永远保留」，由 FAQ 权限列解析（Extreme User 那一行），
// 这里只覆盖门槛、不动 keep_alive。注：「Veteran User 及以上…封存账号后不会被删除」是封存豁免，不算保号。
var hddolbyRequirementSpecs = []builtinLevelSpec{
	{Name: "Power User", Requirements: "注册时间大于 2 周，做种积分大于 60000，下载量大于 120 GB，且分享率大于 2.0"},
	{Name: "Elite User", Requirements: "注册时间大于 4 周，做种积分大于 120000，下载量大于 256 GB，且分享率大于 2.5"},
	{Name: "Crazy User", Requirements: "注册时间大于 8 周，做种积分大于 240000，下载量大于 512 GB，且分享率大于 3.0"},
	{Name: "Insane User", Requirements: "注册时间大于 12 周，做种积分大于 360000，下载量大于 768 GB，且分享率大于 3.5"},
	{Name: "Veteran User", Requirements: "注册时间大于 20 周，做种积分大于 600000，下载量大于 1024 GB，且分享率大于 4.0"},
	{Name: "Extreme User", Requirements: "注册时间大于 28 周，做种积分大于 720000，下载量大于 2048 GB，且分享率大于 4.5"},
	{Name: "Ultimate User", Requirements: "注册时间大于 40 周，做种积分大于 1200000，下载量大于 4096 GB，且分享率大于 5.0"},
	{Name: "Nexus Master", Requirements: "注册时间大于 56 周，做种积分大于 1680000，下载量大于 8192 GB，且分享率大于 5.5"},
}

// builtinRequirementSpecs 返回「等级表能抓到、门槛抓不到」的站点的内置升级条件。
// 参数/返回：siteCode 为站点代码或昵称；返回覆盖用的一行行等级门槛（没有则 nil）。
// 失败场景：无。
// 副作用：无。
func builtinRequirementSpecs(siteCode string) []builtinLevelSpec {
	code := strings.ToLower(strings.TrimSpace(siteCode))
	switch {
	case code == "ptfans" || strings.Contains(code, "ptfans"):
		return ptfansRequirementSpecs
	case code == "agsv" || strings.Contains(code, "末日"):
		return agsvRequirementSpecs
	case code == "hddolby" || strings.Contains(code, "杜比"):
		return hddolbyRequirementSpecs
	default:
		return nil
	}
}

// applyBuiltinRequirementOverrides 用内置的门槛覆盖 FAQ 解析出的空 requirements。
//
// 只覆盖 specs 里点名的那些等级，等级名/权限/顺序/保号标记全部保留 FAQ 的解析结果 ——
// 这些站点的 FAQ 等级表本身是准的，缺的只是那几行门槛文本。
func applyBuiltinRequirementOverrides(siteCode string, levels []UserLevel) {
	specs := builtinRequirementSpecs(siteCode)
	if len(specs) == 0 || len(levels) == 0 {
		return
	}
	byKey := indexLevelsByKey(levels)
	for _, spec := range specs {
		if index, ok := lookupLevelIndex(byKey, spec.Name); ok {
			levels[index].Requirements = spec.Requirements
		}
	}
}

// piggoLevelSpecs 是 猪猪（piggo / piggo.me）的等级体系。
//
// 为什么要内置：站点改版成 Vue SPA 后没有 faq.php / rules.php 可抓，实验室接口只回当前等级名
// （data.user.class.name），没有等级列表端点（/classes、/levels 等实测全 404）。
// 数值由用户 2026-12-09 提供（站点等级页原文），口径要点：
//   - 阶梯最下面是「烤乳猪」（无额外门槛），「乳猪」才要求分享率 ≥ 0.400 ——
//     与 PT-depiler 内置表（乳猪在前、烤乳猪是降级档）顺序相反，以站点为准；
//   - 下载量单位是 GiB，二师兄的门槛站点写的是 3074 GiB（不是 3072），照抄；
//   - 每级还有一条降级线（分享率掉到 X 以下自动降级），写在 Requirements 末尾；
//   - 邀请奖励只写在「第一次升上来」的那几级。
//
// 隐藏等级（VIP / 工作组 / 管理组）不能靠做种量升上去，全部标 Special：
// 前端默认不展示，只有当前角色正好是这一级时才显示（例如当前是「保种员」就只多出这一行）。
//
// 保号：站点写明「天蓬元帅及以上账号永久保留」，因此保号线落在天蓬元帅。
// 「香猪及以上封存账号后不会被删除」是封存豁免，不算保号（与 NexusPHP 同口径）。
var piggoLevelSpecs = []builtinLevelSpec{
	{
		Name:         "烤乳猪",
		Requirements: "阶梯最低一级，没有额外门槛。",
	},
	{
		Name:         "乳猪",
		Requirements: "分享率 ≥ 0.400。",
	},
	{
		Name:         "猪仔",
		Requirements: "注册满 4 周，做种积分 ≥ 40000，下载量 ≥ 100 GiB，分享率 ≥ 2.000；分享率掉到 1.950 以下会降级。",
	},
	{
		Name:         "香猪",
		Requirements: "注册满 8 周，做种积分 ≥ 80000，下载量 ≥ 300 GiB，分享率 ≥ 2.500；分享率掉到 2.450 以下会降级。",
	},
	{
		Name:         "野猪",
		Requirements: "注册满 15 周，做种积分 ≥ 150000，下载量 ≥ 500 GiB，分享率 ≥ 3.000；分享率掉到 2.950 以下会降级。",
		Privileges:   "第一次升上来送 1 个邀请。",
	},
	{
		Name:         "猪王",
		Requirements: "注册满 25 周，做种积分 ≥ 250000，下载量 ≥ 1024 GiB，分享率 ≥ 3.500；分享率掉到 3.450 以下会降级。",
	},
	{
		Name:         "猪妖",
		Requirements: "注册满 40 周，做种积分 ≥ 400000，下载量 ≥ 2048 GiB，分享率 ≥ 4.000；分享率掉到 3.950 以下会降级。",
		Privileges:   "第一次升上来送 2 个邀请。",
	},
	{
		Name:         "二师兄",
		Requirements: "注册满 60 周，做种积分 ≥ 600000，下载量 ≥ 3074 GiB，分享率 ≥ 4.500；分享率掉到 4.450 以下会降级。",
	},
	{
		Name:         "净坛使者",
		Requirements: "注册满 80 周，做种积分 ≥ 800000，下载量 ≥ 4096 GiB，分享率 ≥ 5.000；分享率掉到 4.950 以下会降级。",
		Privileges:   "第一次升上来送 3 个邀请。",
	},
	{
		Name:         "天蓬元帅",
		Requirements: "注册满 100 周，做种积分 ≥ 1000000，下载量 ≥ 6144 GiB，分享率 ≥ 6.000；分享率掉到 5.950 以下会降级。",
		Privileges:   "第一次升上来送 5 个邀请；天蓬元帅及以上账号永久保留。",
		KeepAlive:    true,
	},
	// 以下为隐藏等级：只在当前角色正好是这一级时显示。
	{Name: "VIP", Special: true},
	{Name: "官窑大使", Special: true},
	{Name: "荣誉会员", Special: true},
	{Name: "养老族", Special: true},
	{Name: "卓越养老族", Special: true},
	{Name: "客服", Special: true},
	{Name: "保种员", Special: true},
	{Name: "发布员", Special: true},
	{Name: "审核员", Special: true},
	{Name: "Moderator", Special: true},
	{Name: "Administrator", Special: true},
	{Name: "SysOp", Special: true},
	{Name: "主管", Special: true},
}

// builtinSiteLevels 返回站点内置的等级体系（青蛙、朱雀、YemaPT 这类「站点自己抓不到等级表」的站）。
// 参数/返回：siteCode 为站点代码或昵称；返回等级列表与是否存在内置表。
// 失败场景：无。
// 副作用：无。
func builtinSiteLevels(siteCode string) ([]UserLevel, bool) {
	code := strings.ToLower(strings.TrimSpace(siteCode))
	var specs []builtinLevelSpec
	switch {
	case code == "qingwapt" || strings.Contains(code, "青蛙"):
		specs = qingwapLevelSpecs
	case code == "zhuque" || strings.Contains(code, "朱雀"):
		specs = zhuqueLevelSpecs
	case code == "yemapt" || strings.Contains(code, "yema"):
		specs = yemaptLevelSpecs
	case code == "sunny" || strings.Contains(code, "sunnypt"):
		specs = sunnyLevelSpecs
	case code == "mypt" || strings.Contains(code, "我的pt"):
		specs = myptLevelSpecs
	case code == "colapt" || strings.Contains(code, "可乐"):
		specs = colaptLevelSpecs
	case code == "piggo" || strings.Contains(code, "猪猪"):
		specs = piggoLevelSpecs
	default:
		return nil, false
	}
	levels := make([]UserLevel, 0, len(specs))
	for index, spec := range specs {
		levels = append(levels, UserLevel{
			Name:         spec.Name,
			Order:        index,
			Requirements: spec.Requirements,
			Privileges:   spec.Privileges,
			// 只有站点明确写了「永久保留账号」的那一级才标保号，其余交给用户手动指定。
			KeepAlive: spec.KeepAlive,
			Special:   spec.Special,
		})
	}
	return levels, true
}

// builtinLevelAliases 给「等级表能抓到、但站点只在等级页/后台里写别名」的站点补中文别名。
//
// 龙PT（longpt）的 faq.php 只印英文等级名，站点实际的「恐龙」别名（甲龙 / 迅猛龙 / 霸王龙…）
// 只出现在等级说明里；补上以后弹窗的等级阶梯与用户页显示的等级名一致，
// 也避免用户以为抓错了站点。键为 FAQ 里的英文等级名，值为带别名的展示名。
var builtinLevelAliases = map[string]map[string]string{
	"longpt": {
		"Peasant":       "Peasant(无颚龙)",
		"Power User":    "Power User(甲龙)",
		"Elite User":    "Elite User(迅猛龙)",
		"Crazy User":    "Crazy User(双嵴龙)",
		"Insane User":   "Insane User(神翼龙)",
		"Veteran User":  "Veteran User(棘龙)",
		"Extreme User":  "Extreme User(泰坦巨龙)",
		"Ultimate User": "Ultimate User(沧龙)",
		"Nexus Master":  "Nexus Master(霸王龙)",
	},
}

// applyBuiltinLevelAliases 按内置别名表重命名等级（只改展示名，不动顺序/门槛/权限/保号）。
// 参数/返回：siteCode 为站点代码或昵称；levels 为已解析出的等级表（就地修改）。
// 失败场景：无（表里没有该站或没有对应等级时原样返回）。
// 副作用：就地修改 levels[i].Name。
func applyBuiltinLevelAliases(siteCode string, levels []UserLevel) {
	if len(levels) == 0 {
		return
	}
	code := strings.ToLower(strings.TrimSpace(siteCode))
	aliases, ok := builtinLevelAliases[code]
	if !ok {
		return
	}
	for index := range levels {
		key := keepAliveNameKey(levels[index].Name)
		for plain, shown := range aliases {
			if key == keepAliveNameKey(plain) {
				levels[index].Name = shown
				break
			}
		}
	}
}

// builtinKeepAliveNames 指定「FAQ 没写保号规则、但站点/用户明确保号线」的站点。
//
// 躺平站（tangpt）的 FAQ 只写了标准 NexusPHP 权限文案，没有「永远保留账号」的表述，
// 自动识别会得到「无法判定」；用户 2026-11-28 确认该站默认保号等级是 User，
// 因此这里按站点直出保号线（用户手动指定的保号等级仍会覆盖它）。
var builtinKeepAliveNames = map[string]string{
	"tangpt": "User",
}

// applyBuiltinKeepAlive 用内置保号线覆盖自动识别结果。
// 参数/返回：siteCode 为站点代码或昵称；levels 为等级表（就地清空并重设 KeepAlive）。
// 失败场景：无（没有该站配置或匹配不到等级时保持原样）。
// 副作用：就地修改 levels[i].KeepAlive。
func applyBuiltinKeepAlive(siteCode string, levels []UserLevel) {
	if len(levels) == 0 {
		return
	}
	code := strings.ToLower(strings.TrimSpace(siteCode))
	name, ok := builtinKeepAliveNames[code]
	if !ok {
		return
	}
	index, found := lookupLevelIndex(indexLevelsByKey(levels), name)
	if !found {
		return
	}
	for i := range levels {
		levels[i].KeepAlive = i == index
	}
}
