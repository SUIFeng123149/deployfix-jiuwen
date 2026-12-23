package verify

// 云原生「部署之后」的深检（`CURRENT.md` 产品能力审查 P1）。
//
// 病根：`VerifyK8s` 的判据是「Pod 全 Ready」（`k8s.go:168-177`），而用户能不能打开
// 页面，还取决于三件 Pod 状态完全看不见的事：
//
//	① Service 的 selector 有没有选到这些 Pod（选不到 ⇒ Endpoints 为空 ⇒ 谁都连不上）；
//	② Ingress 指的那个 Service 存不存在；
//	③ Ingress 挂的 TLS 证书过期了没有。
//
// 这三件都满足「Pod 全绿、浏览器白屏」，正是产品承诺的反面：会话说「已成功部署」，
// 用户打开浏览器却是 502 / 证书错误。
//
// # 判据纪律（D74 / D78 / D81）
//
//   - **只有正面证据才判失败**：Endpoints 为空、后端 Service 不存在、证书已过期；
//   - **查不动不判失败**：kubectl 报错 / 集群不可达 / 证书解不开 ⇒ 写一行「确认不了」，
//     判定保持原样（环境限制不是部署失败，D15）；
//   - **什么都没有就不说话**：命名空间里没有匹配的 Service / Ingress（纯 Job / CronJob）
//     ⇒ 一行都不加，老行为逐字节不变。
//
// 开关是 `Deps.DeepCluster`：金标假件不设它 ⇒ 一次 kubectl 都不多跑（`calls` 序列不变），
// 生产装配（`System`）恒置 true。
import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/pytext"
)

// EnvCABundle 是"额外的根证书 bundle"位置（M5 · C2，v0.56.186）。
//
// **为什么是环境变量而不是 `--ca`**：命令树是冻结契约（根 32 个 subs / 214 个参数 /
// `testdata/command_tree.json`），加一个参数要连带打红四个金标；而这条能力只影响
// 「链验不验得到根」，不影响任何部署动作，用环境变量接入面最小。
//
// 语义（三态，与 `checkTLSSecret` 同档）：
//
//	不设           → 只用系统根池（默认行为，与今天完全一致）；
//	设了且能读能解 → 系统根池 **+** 这个 bundle 里的根（自签 / 私有 CA 的集群靠它）；
//	设了但读不到   → **确认不了**（不许把"没读成"折成"链不全"，那是两件事）。
const EnvCABundle = "DEPLOYFIX_VERIFY_CA_BUNDLE"

// 读 bundle **每次深检都读一遍**（不缓存）：深检一次最多一条 Ingress，读一个小文件的开销
// 远小于"缓存住一个已经换过的路径"带来的判据漂移 —— 验收程序会在同一个进程里换 bundle。

// deepExposure 在 Pod 就绪之后补查「用户真的打得开吗」。返回 (ok, lines)。
func deepExposure(deps Deps, app, namespace string) (bool, []string) {
	lines := []string{}
	ok := true

	var services svcDoc
	if reason := kubectlList(deps, []string{"get", "services", "-n", namespace, "-o", "json"}, &services); reason != "" {
		return true, []string{"  深检跳过（Service）：" + reason}
	}
	names := map[string]bool{}
	for _, item := range services.Items {
		names[item.Metadata.Name] = true
	}

	// NodePort 真探一次（P1 边界里登记的那条）：分配了 nodePort ⇒ 这个端口在集群每个节点上都该开着。
	// 探得通是**正面证据**（链路确实通到那台机器）；探不通不判失败 —— 集群可能根本不在本机、
	// 防火墙只放行特定网段、kind / minikube 的端口映射又只在容器里（理由同 Ingress Pending）。
	for _, item := range services.Items {
		if !matchesWorkload(item.Metadata.Name, app) {
			continue
		}
		port := nodePortOf(item)
		if port == 0 {
			continue
		}
		status, detail := nodePortProbe(deps, port)
		switch status {
		case "ok":
			lines = append(lines, "  Service "+item.Metadata.Name+"：NodePort "+strconv.Itoa(port)+" 从本机连得上 ✓")
		case "unreachable":
			lines = append(lines, "  Service "+item.Metadata.Name+"：NodePort "+strconv.Itoa(port)+
				" 从本机连不上（"+detail+"）—— 集群可能不在这台机器上、或被防火墙挡着，不据此判失败")
		default:
			lines = append(lines, "  Service "+item.Metadata.Name+"：NodePort "+strconv.Itoa(port)+" 确认不了（"+detail+"）")
		}
	}

	var endpoints epDoc
	if reason := kubectlList(deps, []string{"get", "endpoints", "-n", namespace, "-o", "json"}, &endpoints); reason != "" {
		lines = append(lines, "  深检跳过（Endpoints）："+reason)
	} else {
		for _, item := range endpoints.Items {
			if !matchesWorkload(item.Metadata.Name, app) {
				continue
			}
			if !hasReadyAddress(item.Subsets) {
				lines = append(lines, "  Service "+item.Metadata.Name+
					"：没有就绪端点 ✗（Pod Ready 但 Service 没选到它 —— selector 多半对不上）")
				ok = false
			}
		}
	}

	var ingresses ingDoc
	if reason := kubectlList(deps, []string{"get", "ingress", "-n", namespace, "-o", "json"}, &ingresses); reason != "" {
		lines = append(lines, "  深检跳过（Ingress）："+reason)
		return ok, lines
	}
	for _, item := range ingresses.Items {
		backends := ingressBackends(item)
		if !anyMatches(backends, app) {
			continue
		}
		for _, backend := range backends {
			if !names[backend] {
				lines = append(lines, "  Ingress "+item.Metadata.Name+"：指向的 Service "+backend+" 不存在 ✗")
				ok = false
			}
		}
		if len(item.Status.LoadBalancer.Ingress) == 0 {
			lines = append(lines, "  Ingress "+item.Metadata.Name+
				"：还没有分配外部地址（Pending）—— 此刻外部访问打不开，但可能只是还没分配完，不据此判失败")
		}
		for _, tls := range item.Spec.TLS {
			if tls.SecretName == "" {
				continue
			}
			certOK, certLine := checkTLSSecret(deps, tls.SecretName, namespace, item.Metadata.Name)
			if certLine != "" {
				lines = append(lines, certLine)
			}
			if !certOK {
				ok = false
			}
		}
	}
	return ok, lines
}

// checkTLSSecret 验 Ingress 挂的证书：过期 = 失败，快到期 = 警告，解不开 = 确认不了。
//
// M5 · C2（v0.56.186）：在"过期"与"能解析"之外补一层**证书链校验** —— 解 PEM 后按
// `cert.CheckSignatureFrom` 逐级验到根（系统根池，或系统根池 + `DEPLOYFIX_VERIFY_CA_BUNDLE`
// 指的那个 bundle）。三种结局必须分开说：
//
//	链验证通过      → 不说话（与今天一样安静；快到期那句照旧）
//	链**完整但错**  → 「链验不过」如实写，但**不判失败** —— 与今天同一档（确认不了）
//	链不全 / 无根   → 「确认不了」，不判失败
//
// 为什么"链不全不判失败"：自签集群、私有 CA、只挂了叶子证书、Ingress 换了 CA 而 Secret
// 还没轮换 —— 这些都**不是部署失败**，是"我们看不到全貌"。判失败会造假红（D74 / D78 / D81）。
//
// **边界**（M5 卡里写死的）：不做 OCSP / CRL；**不做主机名校验**（Ingress 的 host 与证书
// SAN 对不上是常见部署形态 —— 硬判会造假红）。
func checkTLSSecret(deps Deps, secret, namespace, ingress string) (bool, string) {
	var doc secretDoc
	if reason := kubectlList(deps, []string{"get", "secret", secret, "-n", namespace, "-o", "json"}, &doc); reason != "" {
		return true, "  Ingress " + ingress + " 的证书（secret " + secret + "）：确认不了（" + reason + "）"
	}
	raw, known := doc.Data["tls.crt"]
	if !known || raw == "" {
		return true, "  Ingress " + ingress + " 的 secret " + secret + " 里没有 tls.crt —— 证书这块确认不了"
	}
	der, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return true, "  Ingress " + ingress + " 的证书解不开（base64）—— 确认不了"
	}
	certs, err := parsePEMChain(der)
	if err != nil || len(certs) == 0 {
		return true, "  Ingress " + ingress + " 的证书不是一个 PEM 块 —— 确认不了"
	}
	cert := certs[0]
	now := time.Now()
	if now.After(cert.NotAfter) {
		return false, "  Ingress " + ingress + " 的证书（" + cert.Subject.CommonName + "）已于 " +
			cert.NotAfter.Format("2006-01-02") + " 过期 ✗"
	}
	// M5 · C2：过期之外补一层链校验。**它不判失败**（见函数注释），只把"确认不了"说清楚。
	chainNote := chainVerdict(deps, certs)
	if remaining := cert.NotAfter.Sub(now); remaining < 7*24*time.Hour {
		line := fmt.Sprintf("  Ingress %s 的证书还有 %d 天到期 ⚠",
			ingress, int(remaining.Hours()/24))
		if chainNote != "" {
			line += "；" + chainNote
		}
		return true, line
	}
	if chainNote != "" {
		return true, "  Ingress " + ingress + " 的证书（" + cert.Subject.CommonName + "）：" + chainNote
	}
	return true, ""
}

// parsePEMChain 把 `tls.crt` 里**全部** PEM 块解成证书（叶子在前，中间证书跟在后面）。
//
// 不只看第一块（v0.56.186）：K8s 的 `tls.crt` 惯例是"叶子 + 中间证书"整条链都塞进去，
// 只解第一块就等于把中间证书丢了 —— 链永远验不到根，每个集群都会被说"确认不了"。
//
// 坏块**跳过而不是整体失败**：证书包里混进一条注释/一段空白不该让整条链消失
// （叶子那块坏了由调用方按 \"不是一个 PEM 块\" 处理）。
func parsePEMChain(der []byte) ([]*x509.Certificate, error) {
	certs := []*x509.Certificate{}
	rest := der
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			if len(certs) == 0 {
				return nil, err
			}
			continue
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, x509.ErrUnsupportedAlgorithm
	}
	return certs, nil
}

// chainVerdict 验一张叶子证书能不能沿 `CheckSignatureFrom` 逐级走到根。
//
// 返回空串 = 链验通过；否则是「确认不了」那句话（**不判失败**，见 `checkTLSSecret`）。
//
// 判据分三层说，一层都不许折成「失败」（措辞不同只是因为修法不同）：
//
//	① 根池拿不到（`DEPLOYFIX_VERIFY_CA_BUNDLE` 读不到 / 解不开）→ 「确认不了」，点名原因；
//	② 链不全（往上一级找不到签发者、根不在任何根池里）→ 「确认不了」；
//	③ 链凑齐了但某一级签名验不过 → 「确认不了」。
//
// **为什么还要走一遍 `x509.Verify`**：显式走链只能走"枚举得出来"的根 —— bundle 里那几张
// 与证书包里自带的自签根。系统根池在 Windows / macOS 上是**懒的**（`SystemCertPool()` 回一个
// 没有证书的池子，验签交给平台），枚举不出来。所以显式走不到根时再拿整池判一次 ——
// 两条路都走不通才算「确认不了」。
func chainVerdict(deps Deps, chain []*x509.Certificate) string {
	roots, note := rootPoolOf(deps)
	if note != "" {
		return note
	}
	if note, done := walkChain(roots, chain); done {
		return note
	}
	// 显式走不到根：交给 x509.Verify（系统根池 + bundle；平台验证器在这一层生效）。
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := chain[0].Verify(x509.VerifyOptions{
		Roots:         roots.pool,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err == nil {
		return ""
	} else {
		var unknown x509.UnknownAuthorityError
		if errors.As(err, &unknown) {
			return "证书链确认不了（链不全：从「" + certName(chain[0]) +
				"」往上一级找不到签发者，验不到根）"
		}
		return "证书链确认不了（链验不过：" + pytext.TruncateRunes(err.Error(), 100) + "）"
	}
}

// chainRoots 是"链校验能用的根"的两档：整池（给 `x509.Verify`）+ 枚举得出来的那几张（给显式走链）。
type chainRoots struct {
	pool     *x509.CertPool
	explicit []*x509.Certificate
}

// rootPoolOf 组出根池：系统根池 + `DEPLOYFIX_VERIFY_CA_BUNDLE` 指的 bundle（可选）。
//
// 第二个返回值非空 = 「根池拿不到」⇒ 调用方**直接**按「确认不了」处理。**不许**退化成
// 「读不到就用系统根池硬验」：用户明明指定了私有 CA，我们没读成就说链不全，是冤枉人家
// （与 D15「环境限制不是部署失败」同一档，但这次连"环境"都不是，是我们没读到）。
func rootPoolOf(deps Deps) (chainRoots, string) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	out := chainRoots{pool: pool}
	if deps.Getenv == nil {
		return out, ""
	}
	bundlePath := strings.TrimSpace(deps.Getenv(EnvCABundle))
	if bundlePath == "" {
		return out, ""
	}
	data, err := os.ReadFile(bundlePath)
	if err != nil {
		return out, "证书链确认不了（" + EnvCABundle + " 指的 " + bundlePath +
			" 读不到：" + pytext.TruncateRunes(err.Error(), 80) + "）"
	}
	certs, err := parsePEMChain(data)
	if err != nil || len(certs) == 0 {
		return out, "证书链确认不了（" + EnvCABundle + " 指的 " + bundlePath +
			" 里没有可用的 PEM 证书）"
	}
	for _, cert := range certs {
		pool.AddCert(cert)
		out.explicit = append(out.explicit, cert)
	}
	return out, ""
}

// walkChain 显式逐级验：从叶子往上一级一级 `CheckSignatureFrom`，直到落在**枚举得出来的根**上。
//
// 返回 (说明, 是否已有结论)。`done == false` = 显式走不到根，调用方再拿整池判一次。
func walkChain(roots chainRoots, chain []*x509.Certificate) (string, bool) {
	candidates := append(append([]*x509.Certificate{}, chain...), roots.explicit...)
	path := []*x509.Certificate{chain[0]}
	for step := 0; step <= len(candidates)+1; step++ {
		current := path[len(path)-1]
		if containsCert(roots.explicit, current) {
			return "", true // 落在 bundle 指定的根（或包内自带且被显式信任的根）上
		}
		parent := signerOf(current, candidates, path)
		if parent == nil {
			// 走到头了也没有签发者：可能是自签根（不在信任池里）也可能是断链 ——
			// 两者都**不能**由显式这一路下结论，交给 x509.Verify 拿系统根池判。
			return "", false
		}
		path = append(path, parent)
	}
	return "证书链确认不了（证书包里像是有互签的环，数不清有几级）", true
}

// signerOf 在候选里找「签了 current 的那一张」；已经在链上用过的跳过（防互签成环）。
func signerOf(current *x509.Certificate, candidates []*x509.Certificate,
	path []*x509.Certificate) *x509.Certificate {
	for _, candidate := range candidates {
		if candidate == current || containsCert(path, candidate) {
			continue
		}
		if err := current.CheckSignatureFrom(candidate); err == nil {
			return candidate
		}
	}
	return nil
}

// containsCert 判"这张证书在不在表里"（按对象同一性 —— 这几个列表都来自同一次解析）。
func containsCert(list []*x509.Certificate, target *x509.Certificate) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

// certName 取证书的展示名（新版证书可能没有 CN ⇒ 退回完整 Subject，别印一个空括号）。
func certName(cert *x509.Certificate) string {
	if cert.Subject.CommonName != "" {
		return cert.Subject.CommonName
	}
	return cert.Subject.String()
}

// kubectlList 跑一条只读 kubectl 并把 JSON 解进 out；返回空串表示成功，否则是人话原因。
func kubectlList(deps Deps, args []string, out any) string {
	result, err := deps.Run(append([]string{"kubectl"}, args...), "", 30)
	if err != nil {
		if isGateClosed(err) {
			return "命令闸门关着"
		}
		return "kubectl 执行失败（超时/不可用）"
	}
	if result.Code != 0 {
		if anyContains(strings.ToLower(result.Stderr), KubectlConnectErrors) {
			return "集群不可达"
		}
		return "查询失败：" + pytext.TruncateRunes(result.Stderr, 120)
	}
	if err := json.Unmarshal([]byte(orEmpty(result.Stdout, "{}")), out); err != nil {
		return "输出不可解析"
	}
	return ""
}

// nodePortOf 取这个 Service 分配到的 nodePort（没有就 0）。
//
// 不判 `spec.type`：只有 NodePort / LoadBalancer 会被分配 nodePort，见到非零值就说明
// 「集群在每个节点上开了这个端口」，这正是要探的事实 —— 按类型字符串判反而脆。
func nodePortOf(item svcItem) int {
	for _, port := range item.Spec.Ports {
		if port.NodePort > 0 {
			return port.NodePort
		}
	}
	return 0
}

// nodePortProbe 探一次「这个 NodePort 在本机能不能连上」。
//
// 三种结局必须分开说（D74 / D81）：连得上 = 正面证据；连不上 = 只提醒、绝不判失败；
// 探不了 = 如实说探不了（闸门关着 / 这层没接 Connect），不许把「没探」说成「不通」。
func nodePortProbe(deps Deps, port int) (string, string) {
	if deps.Connect == nil {
		return "unknown", "这层没接网络探测（Connect 是空的）"
	}
	reachable, err := PortReachable(deps, port, "127.0.0.1", 2.0)
	if err == nil && reachable {
		return "ok", ""
	}
	if err != nil {
		if isGateClosed(err) {
			return "unknown", "网络探测闸门关着（" + EnvAllowNetwork + "=1）"
		}
		return "unreachable", pytext.TruncateRunes(err.Error(), 80)
	}
	return "unreachable", "连接被拒绝"
}

func matchesWorkload(name, app string) bool {
	return name == app || strings.HasPrefix(name, app+"-")
}

func anyMatches(names []string, app string) bool {
	for _, name := range names {
		if matchesWorkload(name, app) {
			return true
		}
	}
	return false
}

func hasReadyAddress(subsets []epSubset) bool {
	for _, subset := range subsets {
		if len(subset.Addresses) > 0 {
			return true
		}
	}
	return false
}

func ingressBackends(item ingItem) []string {
	out := []string{}
	for _, rule := range item.Spec.Rules {
		for _, path := range rule.HTTP.Paths {
			if name := path.Backend.Service.Name; name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

// svcItem 只取深检要用的那几格：名字（判归属）+ 端口（NodePort 真探，v0.56.172）。
type svcItem struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Type  string `json:"type"`
		Ports []struct {
			Port     int `json:"port"`
			NodePort int `json:"nodePort"`
		} `json:"ports"`
	} `json:"spec"`
}

type svcDoc struct {
	Items []svcItem `json:"items"`
}

type epSubset struct {
	Addresses []struct {
		IP string `json:"ip"`
	} `json:"addresses"`
}

type epDoc struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Subsets []epSubset `json:"subsets"`
	} `json:"items"`
}

type ingItem struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		TLS []struct {
			SecretName string `json:"secretName"`
		} `json:"tls"`
		Rules []struct {
			HTTP struct {
				Paths []struct {
					Backend struct {
						Service struct {
							Name string `json:"name"`
						} `json:"service"`
					} `json:"backend"`
				} `json:"paths"`
			} `json:"http"`
		} `json:"rules"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []struct {
				IP       string `json:"ip"`
				Hostname string `json:"hostname"`
			} `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type ingDoc struct {
	Items []ingItem `json:"items"`
}

type secretDoc struct {
	Data map[string]string `json:"data"`
}
