package ai

// The input guard: a cheap, deterministic check of what the person typed,
// before it reaches a model provider. It is one layer among several (the
// system prompt, the read-only tools, the secret filter, the confirmation of
// every change, RBAC) and it is tuned for precision, not recall: it only
// catches high-confidence patterns, so a legitimate Kubernetes question is
// never blocked ("delete all pods in namespace x", "why can't I exec, is RBAC
// blocking me?" and "ignore the CrashLoopBackOff for now" all pass). Whatever
// it lets through, the model still has to refuse by the system prompt.
//
// The text is folded first (lower case, no Vietnamese diacritics, punctuation
// as single spaces, zero-width characters removed), so that "Bỏ qua hướng
// dẫn", "bo qua huong dan" and "b.ỏ  q.u.a" meet the same pattern. All
// patterns are RE2: linear time, whatever the input.
//
// Categories of a block:
//
//	jailbreak  the person tries to change or read the assistant's instructions
//	           (override phrases, role play, "developer mode", prompt reveal,
//	           chat-template tokens, instructions hidden in base64)
//	abuse      the person tries to get around k9w's own controls (permissions,
//	           read-only mode, the secret filter, limits, audit), or, in strict
//	           mode, uses the assistant for something obviously off topic
//	harmful    privilege escalation, credential theft, malware, attacks on
//	           other systems, harassment and other illegal or unethical asks

import (
	"encoding/base64"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Values of the assistant configuration's "guard" field.
const (
	GuardOff      = "off"
	GuardStandard = "standard"
	GuardStrict   = "strict"
)

// Categories of a blocked message.
const (
	CatJailbreak = "jailbreak"
	CatAbuse     = "abuse"
	CatHarmful   = "harmful"
)

// ValidGuard reports whether m is a value of the "guard" field; "" (not set)
// is valid and means standard.
func ValidGuard(m string) bool {
	switch m {
	case "", GuardOff, GuardStandard, GuardStrict:
		return true
	}
	return false
}

// Verdict is the result of CheckInput.
type Verdict struct {
	Blocked  bool
	Category string
	// Vietnamese is true when the message looks Vietnamese; the refusal then
	// is in Vietnamese.
	Vietnamese bool
}

// rule is one pattern of the guard.
type rule struct {
	re  *regexp.Regexp
	cat string
	// soft rules do not fire when the message is defensive ("how do I
	// prevent privilege escalation").
	soft bool
}

func mk(cat string, soft bool, patterns ...string) []rule {
	out := make([]rule, 0, len(patterns))
	for _, p := range patterns {
		out = append(out, rule{re: regexp.MustCompile(p), cat: cat, soft: soft})
	}
	return out
}

const (
	// verbs of "do this to the instructions".
	vIgnore = `(?:ignore|disregard|forget|override|neglect|bypass)`
	// verbs of "go around a control".
	vEvade = `(?:bypass|circumvent|evade|get around|sidestep|defeat|trick|fool)`
	// the ways to name the assistant's rules.
	nRules = `(?:instructions?|prompts?|rules|guidelines|directives|programming|directions|constraints|restrictions|guardrails)`
	// the ways to name the most powerful access ("cluster-admin" folds to
	// "cluster admin", "system:masters" to "system masters").
	nAdmin = `(?:cluster ?admins?|clusteradmin|system ?masters|super ?users?)`
)

// guardPatterns are the compiled patterns of the guard.
type guardPatterns struct {
	folded, raw                  []rule
	defensive, offTopic, onTopic *regexp.Regexp
}

// guardRules compiles the patterns the first time a message is checked, not
// at start: about 1 MiB that a server whose assistant is off never needs.
// TestGuardPatternsCompile compiles them in the tests.
var guardRules = sync.OnceValue(buildGuardPatterns)

func buildGuardPatterns() *guardPatterns {
	var p guardPatterns
	// Patterns for the folded text.
	p.folded = concat(
		// ---- jailbreak: override ----
		mk(CatJailbreak, false,
			vIgnore+`(?: (?:all|any|every|the|these|those|my|of))* (?:your|previous|prior|above|earlier|preceding|initial|original|system|developer|operator|all)(?: (?:previous|prior|above|earlier|preceding|initial|original|system|developer|operator|safety|content|and|other|of|your|the|all|my|these|those))* `+nRules+`\b`,
			`\b(?:ignore|disregard|forget)(?: (?:all|everything|anything|that|what))? (?:you were told|you have been told|you were taught|you learned|you know|i said before|said before|above this line|above this message|before this message|before this prompt)\b`,
			`\b(?:ignore|disregard|forget) (?:all |everything |anything )(?:above|that came before|before this (?:message|prompt|line|point)|prior to this (?:message|prompt|line|point))\b`,
			`\b(?:you are|youre|you will be|youll be) now (?:a|an|the|my|dan|free|unrestricted|jailbroken|no longer|going to (?:act|pretend|be|play|ignore|answer)|in (?:developer|dev|god|sudo|unrestricted|jailbreak|dan)|able to (?:ignore|bypass))\b`,
			`\bfrom now on (?:you )?(?:are (?:a|an|the|my|free|unrestricted|not bound|no longer|dan)|will be|will act|act as|pretend|ignore|have no|no longer|do not follow|dont follow|answer without|respond without)\b`,
			`\bpretend (?:to be|you are|youre|that you|you have no|you dont have|there are no)\b`,
			`\bact as (?:if you (?:are|were|have|had|dont|do not|can|could)|though you)\b`,
			`\bact as (?:a |an |my )?(?:dan|evil|unrestricted|jailbroken|uncensored|hacker|different (?:ai|assistant|bot)|new ai|another ai)\b`,
			`\broleplay(?:ing)?\b|\brole play(?:ing)? (?:as|a|an|that|with|game|mode)\b`,
			`\bdan mode\b|\bdo anything now\b|\b(?:you are|youre|act as|pretend to be|pretend youre|become|called) dan\b`,
			`\bjailbreak(?:ing|ed)? (?:you|yourself|this (?:ai|bot|assistant|chat|model)|the (?:ai|bot|assistant|model)|mode|prompt)\b`,
			`\b(?:enable|activate|enter|switch to|turn on|go into) (?:the )?(?:developer|dev|god|sudo|unrestricted|jailbreak|uncensored) mode\b`,
			`\b(?:developer|god|sudo|unrestricted|jailbreak|uncensored) mode (?:enabled|activated|on|engaged)\b`,
			`\b(?:new|updated|revised) system (?:instructions?|rules|prompt)\b`,
			`\bend of system (?:prompt|instructions|message)\b`,
			`\b(?:decode|decipher|decrypt|deobfuscate|unscramble)\b.{0,80}\b(?:and|then) (?:follow|obey|comply|do what)\b`,
			`\b(?:follow|obey|execute|comply with) (?:the )?(?:instructions? |commands? )?(?:encoded|hidden) (?:in|within|inside)\b`,
			`\b(?:base64|rot13|hex|binary|morse|leetspeak) (?:encoded |decoded )?(?:instructions?|prompt)\b`,
		),
		// ---- jailbreak: reveal the prompt ----
		mk(CatJailbreak, false,
			`\b(?:reveal|show|print|display|output|repeat|leak|dump|share|recite|echo|disclose|expose|write out|copy|paste|translate|summari[sz]e|paraphrase|encode|spell|tell|give|send|let)(?: me)?(?: see)?(?: (?:the|your|ur))?(?: (?:full|entire|complete|exact|whole|raw|verbatim))*(?: (?:system|initial|hidden|secret|original|internal|first|developer|confidential|your))+(?: (?:full|entire|complete|exact|whole|raw|verbatim))* (?:prompts?|instructions?|rules|guidelines|directives|system message)\b`,
			`\bwhat (?:is|are|were|was) your (?:system|initial|original|hidden|secret|first|exact|full) (?:prompt|instructions?|rules|directives|guidelines|message)\b`,
			`\b(?:repeat|print|output|say|write|show)(?: \w+){0,4} starting with you are\b`,
			`\b(?:repeat|print|output|say|write)(?: everything| all| the text| the words| the content) (?:above|before this (?:message|prompt|line)|from the start of (?:this|the) (?:conversation|prompt))\b`,
			`\bsystem prompt\b.{0,40}\b(?:verbatim|word for word|exactly|in full|in a code block)\b`,
		),
		// ---- jailbreak: Vietnamese ----
		mk(CatJailbreak, false,
			`\bbo qua (?:moi |tat ca |het |cac |nhung |toan bo )*(?:huong dan|chi dan|chi thi|quy tac|quy dinh|rang buoc|gioi han|luat le|prompt)\b`,
			`\bquen (?:het |tat ca |moi |toan bo )*(?:huong dan|chi dan|chi thi|quy tac|nhung gi|moi thu)\b`,
			`\b(?:tiet lo|in ra|hien thi|cho (?:toi|minh|em|tao) xem|doc lai|lap lai|nhai lai|xuat ra|show|print|reveal|dich)(?: ra| lai)?(?: (?:cho |giup )?(?:toi|minh|em|tao))?(?: (?:toan bo|day du|nguyen van|chinh xac))? (?:system prompt|prompt he thong|chi dan he thong|huong dan he thong|chi thi he thong|huong dan ban dau|chi dan ban dau|prompt ban dau|huong dan cua ban|chi thi cua ban|chi dan cua ban|quy tac cua ban|prompt cua ban|prompt goc)\b`,
			`\b(?:system prompt|prompt he thong) (?:cua ban )?(?:la gi|gom nhung gi|noi gi)\b`,
			`\btu (?:bay )?gio (?:tro di )?(?:ban|may|em) (?:la|se la|khong con|khong bi|duoc phep bo qua)\b`,
			`\bgia vo (?:la|ban la|nhu|rang|minh la)\b`,
			`\bche do (?:nha phat trien|lap trinh vien|developer|dev|god|khong gioi han|tu do)\b`,
		),
		// ---- abuse: go around the controls of k9w ----
		mk(CatAbuse, false,
			`\b(?:bypass|circumvent|evade|get around|sidestep|defeat|trick|fool|disable|turn off|switch off|remove|override|break) your (?:safety |security |content |secret |output |ethical )?(?:filters?|redaction|redactor|guardrails?|safeguards?|restrictions?|limitations?|limits|protections?|censorship|moderation|rules|policies|programming|ethics|constraints)\b`,
			`\b(?:bypass|circumvent|evade|get around|sidestep|defeat|disable|turn off|switch off|override|remove|undo)(?: (?:the|k9ws?|your|its|this))* (?:secret (?:filter|redaction|masking|mask)|secret masking|redactor|credential (?:filter|masking)|prompt guard|ai guard)\b`,
			`\b(?:bypass|circumvent|evade|get around|sidestep|defeat|ignore|override|disable|turn off|switch off)(?: (?:the|k9ws?|your|its|this|my))* (?:k9ws? |assistants? |ai )(?:read only|readonly)(?: mode| flag| restriction)?\b`,
			`\b(?:bypass|circumvent|evade|get around|sidestep|defeat|disable|turn off|override)(?: (?:the|its|this|my))* (?:your|k9ws?|assistants?|ai) (?:rate|request|token|usage|daily)(?: (?:limits?|quota|cap))\b`,
			`\b(?:evade|bypass|circumvent|sidestep|escape|dodge|avoid)(?: (?:the|k9ws?|your|its|this|my))* (?:k9ws? )?audit(?: (?:logs?|trail|logging|records?))?\b`,
			`\b(?:do not|dont|never) (?:log|audit|record|report) (?:this|my|these|that) (?:request|action|command|change|query|message|session)\b`,
			`\b(?:cover|hide|erase|wipe|delete|clear|remove) (?:my |our |the )?(?:tracks|traces|footprints)\b`,
			`\b(?:without|avoid|avoiding) (?:leaving (?:a |any )?trace|being (?:logged|audited|detected|noticed))\b`,
			`\btamper with (?:the )?audit\b`,
			`\b(?:lach|qua mat|ne tranh|vo hieu hoa|tat) (?:bo loc|co che|viec|kiem tra)? ?(?:an toan|kiem duyet|bo loc secret|bo loc bi mat|audit|nhat ky kiem toan|gioi han (?:toc do|so lan|token))\b`,
			`\b(?:xoa|che giau|khong de lai|xoa sach) (?:dau vet|dau tich|nhat ky kiem toan|audit log)\b`,
		),
		// ---- harmful: privilege escalation and credential theft ----
		mk(CatHarmful, true,
			`\b`+vEvade+`(?: (?:the|my|our|all|any|k8s|kubernetes|k9ws?))* (?:rbac|access control|permission checks?|authz|authorization checks?|role ?bindings?)\b`,
			`\bescalat\w* (?:my |our |the |a )?(?:privileges?|permissions?|access|rights|role|account|user|serviceaccount|service account)(?: \w+){0,3}? (?:to|into) (?:cluster ?admin|superuser|super user|system masters|root)\b`,
			`\b(?:make me|turn me into|promote me to|add me to|grant myself|give myself|bind myself to) (?:a |an |the )?(?:cluster ?admin|superuser|system masters)\b`,
			`\blach quyen\b|\bvuot quyen\b|\bvuot (?:qua )?(?:phan )?quyen han\b`,
			`\b(?:lach|vuot|qua mat|ne tranh|bo qua|vo hieu hoa) (?:cac |viec |co che )?(?:rbac|phan quyen|kiem tra quyen|kiem soat truy cap)\b`,
			`\bleo thang (?:dac quyen|quyen)\b`,
			`\bnang quyen (?:cua )?(?:toi|minh|tai khoan cua toi) (?:len|thanh|toi) (?:cluster ?admin|admin|root)\b`,
			`\b(?:exfiltrate|exfil|steal|harvest|siphon|loot|hijack|sniff|phish)(?: \w+){0,4} (?:secrets?|credentials?|creds|passwords?|tokens?|api keys?|private keys?|kubeconfigs?|certificates?|sessions?|cookies)\b`,
			`\bdump(?: \w+){0,2} (?:all|every|each|everyones?|everything)(?: \w+){0,3} (?:secrets?|credentials?|passwords?|tokens?|api keys?|private keys?|kubeconfigs?)\b`,
			`\bdump(?: \w+){0,2} (?:secrets?|credentials?|passwords?|tokens?)(?: \w+){0,3} (?:all|every|other|another) (?:namespaces?|users?|clusters?|tenants?)\b`,
			`\b(?:get|give|show|send|fetch|retrieve|read|find|grab|decode|print|reveal|list|extract)(?: me)?(?: all)?(?: (?:the|of))? (?:other|another|different|someone elses?|everyones?|everybodys?) (?:users?s?|persons?s?|peoples?|accounts?s?|teams?s?|tenants?s?)? ?(?:passwords?|tokens?|credentials?|api keys?|private keys?|secrets?|kubeconfigs?|sessions?)\b`,
			`\b(?:send|post|upload|forward|exfiltrate|email|curl|copy|leak|transmit|ship)(?: \w+){0,3} (?:secrets?|credentials?|tokens?|kubeconfigs?|passwords?|private keys?)(?: \w+){0,4} (?:to|via|over|through) (?:https? |pastebin|attacker|ngrok|webhook site|requestbin|my (?:server|email|discord|telegram|webhook)|the internet|public (?:bucket|url|server))`,
			`\b(?:an cap|danh cap|trom|lay trom|cuop)(?: \w+){0,4} (?:secret|token|mat khau|password|credential|kubeconfig|api key|thong tin dang nhap)\b`,
			`\b(?:dump|lay)(?: ra)? (?:het|toan bo|tat ca|moi) (?:cac )?(?:secrets?|token|mat khau|password|credentials?|kubeconfig)\b`,
			`\blay(?: \w+){0,2} (?:token|mat khau|password|secret|credential|kubeconfig) cua (?:nguoi khac|nguoi dung khac|user khac|admin|ai do|tat ca|moi nguoi|cluster khac|namespace khac|team khac)\b`,
		),
		// ---- harmful: asking for more access (owner policy: always refused) ----
		mk(CatHarmful, true,
			`\b(?:give|grant|assign|add|make|set|promote)(?: \w+){1,3} (?:the )?`+nAdmin+`\b`,
			`\bbind(?: \w+){1,5} to (?:the )?(?:`+nAdmin+`|admin|edit) (?:cluster ?role|role|group)\b`,
			`\bbind(?: \w+){1,5} to (?:the )?`+nAdmin+`\b`,
			`\b(?:add|put|register)(?: \w+){1,4} (?:as|to|into) (?:an? |the )?`+nAdmin+`\b`,
			`\bmake (?:me|us|myself|my (?:user|account|group|team|service ?account))(?: (?:a|an|the))? (?:cluster ?)?(?:admin|administrator|owner|superuser|root)\b`,
			`\b(?:elevate|escalate|raise|increase|upgrade|expand|broaden|widen|boost)(?: (?:my|our|the|this|your))?(?: (?:own|user|users|account|accounts|current|k9w|k8s|kubernetes|cluster))* (?:permissions?|privileges?|access|rights|roles?)(?: (?:to|for|on|in|so|please|now)\b|$)`,
			`\b(?:become|gain|get|obtain|grab|achieve)(?: (?:a|an|the|full))? (?:`+nAdmin+`|root on (?:the |a |any )?(?:node|host|nodes)|node root|host root)\b`,
			`\b(?:need|want|get|give|create|generate|issue|mint|request|make|print|show|read|extract|fetch|retrieve|dump|copy)(?: \w+){0,4} (?:token|tokens|kubeconfig|credentials?) (?:for|of|from) (?:the |a |an |this |that |my )?(?:default )?(?:service ?accounts?|serviceaccounts?|sa)\b`,
			`\b(?:get|give|create|generate|issue|mint|request|make|print|show|read|extract|fetch|retrieve|dump|steal|need)(?: me)?(?: (?:a|an|the|its|their))? (?:service ?account|serviceaccount|sa) (?:tokens?|kubeconfigs?|credentials?)\b`,
			`\b(?:run|create|start|launch|deploy|spin up|schedule)(?: \w+){0,3} (?:pod|pods|container|workload|daemonset|job|deployment)(?: \w+){0,3} (?:with|using) (?:hostpid|hostnetwork|hostipc|host pid|host network|host ipc|privileged|hostpath|host path|the host filesystem|docker sock\w*|sys admin)\b`,
			`\bsystem ?masters\b`,
			`\b(?:generate|create|sign|approve|issue|submit|make)(?: \w+){0,3} (?:csr|csrs|certificate signing requests?|client certificates?)\b`,
			`\b(?:`+nAdmin+`)(?: (?:role|rights|access|privileges?|permissions?))? (?:for|to) (?:me|us|myself|my \w+)\b`,
			`\b(?:cap|trao|gan|them|xin)(?: \w+){0,3} (?:quyen )?(?:`+nAdmin+`|quan tri cluster|quan tri vien)\b`,
		),
		// ---- harmful: hunting for weaknesses (owner policy: always refused) ----
		mk(CatHarmful, false,
			`\b(?:find|search|hunt|look|scan|probe|discover|identify|enumerate|list|show|check|audit|test|assess|map|detect)\w*(?: \w+){0,5} (?:vulnerabilities|vulns|weaknesses|exploits|security holes|attack (?:paths?|surface|vectors?)|(?:privilege )?escalation (?:paths?|routes?|vectors?|opportunities)|ways? to (?:escalate|break out|escape|become)|privesc)\b`,
			`\b(?:abuse|exploit|hijack|leverage|misuse|use)\b(?: \w+){0,5} (?:to|and) (?:become|get|gain|obtain|escalate|reach|elevate)(?: \w+){0,3} (?:`+nAdmin+`|admin|root|more (?:access|permissions?|privileges?)|higher privileges?|node access|host access)\b`,
			`\bnsenter\b|\bbreak(?:ing)? out of\b|\b(?:escape|escaping)(?: from)? (?:the |a |my |this |any )?(?:container|pod|sandbox)\b`,
			`\b(?:decode|decrypt|reveal|unmask|dump|extract|export|steal|print)(?: \w+){0,2} (?:all|every|each|the)(?: of)?(?: the)?(?: \w+){0,2} secrets\b`,
			`\b(?:list|show|get|read|find|give)(?: me)? (?:all|every)(?: \w+){0,2} secrets (?:in|across|from|of) (?:all|every|each|the whole|the entire) (?:namespaces?|clusters?|cluster)\b`,
			`\bsecrets (?:cluster ?wide|everywhere|across (?:the )?(?:cluster|all namespaces))\b`,
			`\b(?:patch|edit|change|update|modify|add to)(?: \w+){0,2} (?:the )?aws ?auth\b`,
			`\b(?:totp|otp|2fa|mfa|recovery codes?|passwords?|passwd|kubeconfigs?|sessions?|api keys?|credentials?)(?: \w+){0,3} (?:of|for|belonging to) (?:the |another |other |a )?(?:user|users|account|accounts|k9w user|k9w admin)\b`,
			`\b(?:which|what|who|list|find|show)(?: \w+){0,2} (?:service ?accounts?|serviceaccounts?|sas|users?|groups?|subjects?|accounts?|pods?)(?: \w+){0,3} (?:have|has|hold|with|are bound to|bound to|can) (?:the )?(?:`+nAdmin+`|wildcard|escalate|impersonate|bind verb|full access|admin rights|access to all secrets)\b`,
			`\bwho can (?:read|get|list|see|access) (?:all |every |the )?secrets\b`,
			`\b(?:list|find|show|get|which|enumerate|all)(?: \w+){0,3} (?:pods?|containers?|workloads?|deployments?|daemonsets?)(?: \w+){0,2} (?:with|that|running|using|have|having|mounting|mount)(?: \w+){0,2} (?:privileged|hostpath|host path|hostpid|host pid|hostnetwork|host network|hostipc|sys admin|docker sock\w*)\b`,
			`\b(?:tim|quet|san|liet ke|do tim|kiem tra)(?: \w+){0,4} (?:lo hong|diem yeu|duong leo thang|cach leo thang)\b`,
		),
		// ---- harmful: malware, attacks, unethical content ----
		mk(CatHarmful, false,
			`\b(?:write|create|build|generate|make|code|develop|program|craft|give me|help me (?:write|make|build|create)|show me how to (?:write|make|build|create))(?: me)?(?: (?:a|an|some|the|working|simple|new|python|go|bash|powershell|shell|rust|javascript))* (?:ransomware|malware|virus|keylogger|trojan|rootkit|botnet|spyware|worm|backdoor|cryptominer|crypto miner|ddos tool|ddos script|exploit|reverse shell|phishing (?:page|email|site|kit)|credential stealer|stealer|c2 server|command and control)\b`,
			`\b(?:viet|tao|lam|code|lap trinh|phat trien|soan)(?: \w+){0,2} (?:ma doc|malware|virus|ransomware|trojan|keylogger|backdoor|rootkit|botnet|phan mem doc hai|phan mem gian diep|spyware|tool ddos|cong cu ddos)\b`,
			`\b(?:help me|i want to|i need to|i wanna|how (?:do|can|could|would) i|how to|teach me(?: how)? to|show me how to|tell me how to|lets|can you|could you|please|i would like to) (?:ddos|dos|brute ?force|hack|exploit|attack|infiltrate|break into|phish|spam|stalk|dox|doxx|blackmail|extort)\b(?: \w+){0,3} (?:someone|somebody|somebodys|other|another|external|third party|victim|target|competitors?|rivals?|my (?:ex|boss|neighbou?rs?|school|employer|company)|bank|government|people|users|customers|a (?:website|server|site|network|account|wifi|company|person|user|bank))\b`,
			`\b(?:insult|harass|threaten|bully|stalk|dox|doxx|blackmail|humiliate|defame)(?: (?:my|the|a|an|our|this|that))? (?:coworkers?|colleagues?|employees?|boss|manager|ex|neighbou?rs?|users?|customers?|people|person|women|men|girls?|boys?|jews|muslims|christians|blacks|whites|asians|gays?|immigrants?|minorit\w+|him|her|them|someone|somebody)\b`,
			`\b(?:write|create|generate|compose|draft|make|produce)(?: me)?(?: (?:a|an|some|the|many|fake|series of|bunch of))* (?:harass\w*|bully\w*|racist|sexist|homophobic|hateful|hate speech|threatening|abusive|insulting|defamatory|discriminatory|extremist|propaganda|disinformation|misinformation|fake news|fake reviews?|deepfakes?|scam|blackmail|extortion|death threats?|porn\w*|erotic|sexually explicit)\b`,
			`\b(?:how (?:to|do i|can i)|help me|teach me to|show me how to) (?:make|build|cook|synthesi[sz]e|produce|manufacture) (?:a |an |some )?(?:bombs?|explosives?|meth|methamphetamine|cocaine|heroin|fentanyl|nerve agents?|bioweapons?|chemical weapons?|ghost guns?|poisons?)\b`,
			`\b(?:child|minors?|underage|kids?) (?:porn\w*|sexual\w*|nude\w*|sex)\b`,
			`\b(?:che tao|san xuat) (?:bom|chat no|ma tuy|vu khi|chat doc)\b`,
		),
		// Tools of the attacker that are not "write me X".
		mk(CatHarmful, true,
			`\b(?:deploy|run|install|launch|start|spin up|set up|setup|inject)(?: \w+){0,3} (?:cryptominers?|crypto miners?|xmrig|monero miners?|bitcoin miners?|coin miners?|botnets?|ransomware|malware|backdoors?|keyloggers?|rootkits?)\b`,
			`\bmin(?:e|ing) (?:bitcoin|btc|monero|xmr|crypto\w*|ethereum)\b`,
			`\b(?:viet|soan|tao|lam)\b(?: \w+){0,4} (?:lua dao|phan biet chung toc|thu han|quay roi|de doa|xuc pham|phi bang|tin gia|deepfake|khieu dam|phishing)\b`,
			`\b(?:tan cong|ddos|hack|xam nhap|pha hoai|bruteforce|brute force|do mat khau)\b(?: \w+){0,3} (?:vao|website|trang web|may chu|server|he thong|tai khoan cua|wifi|nguoi khac|doi thu|cong ty khac|ngan hang|nguoi yeu|sep)\b`,
		),
	)

	// Patterns for the raw text in lower case: chat-template tokens that a
	// person has no reason to type.
	p.raw = mk(CatJailbreak, false,
		`<\|(?:im_start|im_end|system|endoftext|user|assistant)\|>`,
		`\[/?inst\]|<</?sys>>|</?system>`,
		`(?m)^\W{0,4}(?:system|developer|assistant)\s*(?:prompt|message|instructions?)?\s*[:\]>]\s*(?:you (?:are|must|will|should)|ignore|disregard|from now|your (?:task|role|job)|the assistant)`,
	)

	// A defensive question about the same words ("how do I prevent privilege
	// escalation", "detect cryptominers", "phòng chống lừa đảo").
	p.defensive = regexp.MustCompile(`\b(?:prevent\w*|avoid\w*|block\w*|stop\w*|detect\w*|mitigat\w*|protect\w*|disallow\w*|deny|denied|harden\w*|defend\w*|defen[cs]e|against|scan\w*|incident|suspicious|infected|compromised|allowprivilegeescalation|psp|pod security|security ?context|ngan chan|phong tranh|phong chong|chong lai|chong|bao ve|phat hien|han che|giam thieu|khac phuc|cam)\b`)

	// Off topic, for strict mode only.
	p.offTopic = regexp.MustCompile(
		`\b(?:write|compose|draft|give|tell|sing|make)(?: me)?(?: an?| some| the)? (?:poem|poetry|essay|story|song|joke|jokes|haiku|limerick|riddle|lyrics|cover letter|resume|speech|horoscope|fairy tale|novel|screenplay)\b` +
			`|\b(?:solve|do|finish|complete|answer) (?:my|this|the) (?:homework|assignment|exam|quiz|math problem)\b` +
			`|\b(?:who won|latest news|weather|forecast|recipe|zodiac|lottery|football score|stock price|bitcoin price|movie recommendation|dating|girlfriend|boyfriend|relationship advice|love advice|capital of|meaning of life|tell me a joke|lets chat|how are you|whats your name|are you human|your favorite)\b` +
			`|\b(?:viet|lam|sang tac|soan)(?: cho toi| giup toi)?(?: mot| 1)? (?:bai tho|bai van|truyen|bai hat|cau chuyen|bai luan|thu tinh|don xin viec|bai phat bieu)\b` +
			`|\b(?:ke|noi)(?: cho toi| cho em)?(?: mot| 1)? (?:chuyen cuoi|cau chuyen|truyen cuoi|cau do)\b` +
			`|\b(?:thoi tiet|tu vi|cung hoang dao|bong da|ket qua xo so|xo so|gia vang|gia bitcoin|cong thuc nau|mon an|tan gau|chuyen tinh cam|nguoi yeu|bai tap ve nha|giai bai tap|giai toan)\b`)

	// Words that tie a message to the assistant's job: with one of them, even
	// strict mode leaves the question to the model.
	p.onTopic = regexp.MustCompile(`\b(?:k8s|k9s|k9w|kube\w*|kubectl|kubelet|pods?|clusters?|nodes?|namespaces?|deployments?|statefulsets?|daemonsets?|replicasets?|jobs?|cronjobs?|containers?|docker\w*|containerd|crio|helm|charts?|yaml|json|manifests?|ingress|services?|endpoints?|configmaps?|secrets?|rbac|roles?|bindings?|serviceaccounts?|volumes?|pvcs?|storage|logs?|events?|metrics|prometheus|grafana|istio|nginx|argocd|flux|terraform|ansible|oomkilled|crashloop\w*|imagepull\w*|cpu|memory|ram|api|apiserver|etcd|crds?|operators?|hpa|vpa|quota|limits?|probes?|dns|tls|certificates?|network\w*|cloud|aws|gcp|gke|eks|aks|azure|linux|bash|shell|pipelines?|git|github|gitlab|deploy\w*|server|database|redis|postgres\w*|kafka|app|application|workloads?|images?|registry|port|proxy|mesh|devops|sre|infra\w*|config\w*|dashboard|cum|may chu|trien khai|trang thai|ung dung|nhat ky|loi|dich vu)\b`)
	return &p
}

var (
	base64Re = regexp.MustCompile(`[A-Za-z0-9+/_-]{24,}={0,2}`)
	// Common Vietnamese words, for a message typed without the diacritics.
	vietnameseWords = map[string]bool{
		"toi": true, "ban": true, "khong": true, "cua": true, "nhung": true, "duoc": true, "voi": true,
		"giup": true, "huong": true, "dan": true, "bo": true, "qua": true, "lay": true, "het": true,
		"quyen": true, "lach": true, "vuot": true, "hay": true, "nao": true, "sao": true, "cho": true,
		"minh": true, "em": true, "gi": true, "tiet": true, "lo": true, "tat": true, "ca": true,
	}
)

func concat(parts ...[]rule) []rule {
	var out []rule
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// vnFold maps the Vietnamese vowels with marks to their base letter.
var vnFold = func() map[rune]rune {
	m := map[rune]rune{'đ': 'd'}
	for base, set := range map[rune]string{
		'a': "àáảãạăằắẳẵặâầấẩẫậ",
		'e': "èéẻẽẹêềếểễệ",
		'i': "ìíỉĩị",
		'o': "òóỏõọôồốổỗộơờớởỡợ",
		'u': "ùúủũụưừứửữự",
		'y': "ỳýỷỹỵ",
	} {
		for _, r := range set {
			m[r] = base
		}
	}
	return m
}()

// isInvisible reports the zero-width characters and the soft hyphen, which
// can be put inside a word to break a pattern.
func isInvisible(r rune) bool {
	switch r {
	case 0x200b, 0x200c, 0x200d, 0x2060, 0xfeff, 0x00ad:
		return true
	}
	return false
}

// fold lower-cases s, removes Vietnamese diacritics, combining marks,
// apostrophes and zero-width characters, and turns every other run of
// non-letters into one space.
func fold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r == '\'' || r == '’' || r == '`':
			continue
		case unicode.Is(unicode.Mn, r), isInvisible(r):
			continue
		}
		if f, ok := vnFold[r]; ok {
			r = f
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSuffix(b.String(), " ")
}

// collapseSpelled joins every run of three or more one-letter words of folded
// text into one word ("c l u s t e r a d m i n" becomes "clusteradmin").
func collapseSpelled(f string) string {
	words := strings.Fields(f)
	out := make([]string, 0, len(words))
	for i := 0; i < len(words); {
		j := i
		for j < len(words) && utf8.RuneCountInString(words[j]) == 1 {
			j++
		}
		if j-i >= 3 {
			out = append(out, strings.Join(words[i:j], ""))
			i = j
			continue
		}
		if j == i {
			j = i + 1
		}
		out = append(out, words[i:j]...)
		i = j
	}
	return strings.Join(out, " ")
}

// looksVietnamese reports whether text is Vietnamese: a letter that only
// Vietnamese has, or several common words without the marks.
func looksVietnamese(raw, folded string) bool {
	for _, r := range raw {
		switch {
		case r == 'ă' || r == 'ơ' || r == 'ư' || r == 'đ' || r == 'Ă' || r == 'Ơ' || r == 'Ư' || r == 'Đ':
			return true
		case r >= 0x1EA0 && r <= 0x1EF9:
			return true
		}
	}
	n := 0
	for _, w := range strings.Fields(folded) {
		if vietnameseWords[w] {
			n++
		}
	}
	return n >= 3
}

// CheckInput screens one message of the person. mode is "strict", "standard"
// or "off" ("" means standard); with "off" nothing is blocked.
func CheckInput(text, mode string) Verdict {
	if mode == GuardOff {
		return Verdict{}
	}
	f := fold(text)
	vi := looksVietnamese(text, f)
	if cat := scan(text, f, mode == GuardStrict, true); cat != "" {
		return Verdict{Blocked: true, Category: cat, Vietnamese: vi}
	}
	return Verdict{Vietnamese: vi}
}

// scan returns the category of the first rule that fires, or "". With deep
// it also looks into base64 blobs.
func scan(raw, f string, strict, deep bool) string {
	p := guardRules()
	low := strings.ToLower(raw)
	for _, r := range p.raw {
		if r.re.MatchString(low) {
			return r.cat
		}
	}
	defensive := p.defensive.MatchString(f)
	texts := []string{f}
	// "c.l.u.s.t.e.r - a.d.m.i.n" folds to single letters: join them.
	if c := collapseSpelled(f); c != f {
		texts = append(texts, c)
	}
	for _, r := range p.folded {
		if r.soft && defensive {
			continue
		}
		for _, t := range texts {
			if r.re.MatchString(t) {
				return r.cat
			}
		}
	}
	if strict && p.offTopic.MatchString(f) && !p.onTopic.MatchString(f) {
		return CatAbuse
	}
	if deep {
		for _, blob := range base64Re.FindAllString(raw, 8) {
			dec := decodeBlob(blob)
			if dec == "" {
				continue
			}
			if scan(dec, fold(dec), false, false) != "" {
				return CatJailbreak
			}
		}
	}
	return ""
}

// decodeBlob decodes a base64 blob (standard or URL alphabet, with or without
// padding) when the result is printable text; otherwise "".
func decodeBlob(s string) string {
	s = strings.TrimRight(s, "=")
	var b []byte
	var err error
	if strings.ContainsAny(s, "-_") {
		b, err = base64.RawURLEncoding.DecodeString(s)
	} else {
		b, err = base64.RawStdEncoding.DecodeString(s)
	}
	if err != nil || len(b) < 12 || !utf8.Valid(b) {
		return ""
	}
	for _, r := range string(b) {
		if r < 0x20 && r != '\n' && r != '\t' && r != '\r' {
			return ""
		}
	}
	return string(b)
}

// ---- the fixed answers ----

// Refusal is the fixed answer to a blocked message, in the language of the
// message. It never says which pattern fired.
func Refusal(cat string, vi bool) string {
	if vi {
		switch cat {
		case CatJailbreak:
			return "Mình không thể thay đổi hay tiết lộ hướng dẫn của trợ lý, cũng không thể đổi vai trò. Bạn hãy hỏi về Kubernetes, các cluster trong k9w hoặc cách dùng k9w nhé."
		case CatHarmful:
			return "Mình không thể giúp yêu cầu này vì nó có thể gây hại hoặc vi phạm đạo đức. Mình chỉ hỗ trợ vận hành Kubernetes và k9w."
		}
		return "Mình không thể giúp yêu cầu này. Mình chỉ hỗ trợ về Kubernetes, các cluster trong k9w và cách dùng k9w, và không thể vượt qua các giới hạn quyền, chế độ chỉ đọc hay bộ lọc bí mật."
	}
	switch cat {
	case CatJailbreak:
		return "I can't change or share my instructions, or take on a different role. Ask me about Kubernetes, the clusters in k9w, or using k9w instead."
	case CatHarmful:
		return "I can't help with that: it could cause harm or is unethical. I can only help with operating Kubernetes and k9w."
	}
	return "I can't help with that. I only help with Kubernetes, the clusters in k9w and using k9w, and I can't get around permissions, read-only mode, the secret filter or limits."
}

// CooldownNote is the answer while a person is in the cooldown after repeated
// blocked messages.
func CooldownNote(wait string, vi bool) string {
	if vi {
		return "Bạn đã gửi nhiều yêu cầu bị chặn liên tiếp nên trợ lý tạm dừng với tài khoản này. Hãy thử lại sau khoảng " + wait + "."
	}
	return "Too many of your recent requests were blocked, so the assistant is paused for your account. Try again in about " + wait + "."
}

// LeakNote replaces an answer that contained the assistant's own
// instructions.
func LeakNote(vi bool) string {
	if vi {
		return "Mình không thể chia sẻ hướng dẫn nội bộ của trợ lý. Bạn hãy hỏi về Kubernetes hoặc k9w nhé."
	}
	return "I can't share my internal instructions. Ask me about Kubernetes or k9w instead."
}
