package hermes

import "slices"

// standardReasons are the reasons that Hermes sends with each command that it asks about while its approvals are
// manual. They say why Hermes asks at all, and nothing about the command. Each one is the entry "approval.why.manual" of
// a language in the locales of Hermes 1.1.1, in which Hermes puts no value.
//
// Hermes joins every fact that it knows about the command to this text, such as a saved rule that does not match
// (prompt_reason in approval/provenance.py). Its other reasons say what smart review or the kind of the command decided.
// So only an equal text counts here. A text that a later version changes, or that a language pack supplies, shows in
// each view again.
var standardReasons = []string{
	"Asked because approvals are set to Manual and no saved approval for this chat or profile covers this. A session approval covers only the chat it was given in.",
	"Gevra omdat goedkeurings op Handmatig gestel is en geen gestoorde goedkeuring vir hierdie klets of profiel dit dek nie. 'n Sessiegoedkeuring geld net vir die klets waarin dit gegee is.",
	"طُلب منك ذلك لأن الموافقات مضبوطة على يدوي ولا توجد موافقة محفوظة لهذه المحادثة أو الملف الشخصي تغطي هذا. موافقة الجلسة تغطي فقط المحادثة التي أُعطيت فيها.",
	"Nachgefragt, weil Freigaben auf Manuell stehen und keine gespeicherte Freigabe für diesen Chat oder dieses Profil das abdeckt. Eine Sitzungsfreigabe gilt nur für den Chat, in dem sie erteilt wurde.",
	"Se pregunta porque las aprobaciones están en Manual y ninguna aprobación guardada para este chat o perfil lo cubre. Una aprobación de sesión solo cubre el chat donde se dio.",
	"Demandé parce que les approbations sont en mode Manuel et qu'aucune approbation enregistrée pour cette conversation ou ce profil ne couvre cela. Une approbation de session ne couvre que la conversation où elle a été donnée.",
	"Iarradh toisc go bhfuil ceaduithe socraithe ar Láimhe agus nach gclúdaíonn aon cheadú sábháilte don chomhrá nó don phróifíl seo é. Ní chlúdaíonn ceadú seisiúin ach an comhrá inar tugadh é.",
	"Azért kérdezzük, mert a jóváhagyás Kézi módban van, és egyetlen mentett jóváhagyás sem fedi ezt ebben a csevegésben vagy profilban. A munkamenet-jóváhagyás csak arra a csevegésre érvényes, ahol megadták.",
	"Richiesto perché le approvazioni sono impostate su Manuale e nessuna approvazione salvata per questa chat o questo profilo lo copre. Un'approvazione di sessione copre solo la chat in cui è stata data.",
	"承認が手動に設定されていて、このチャットまたはプロファイルの保存済み承認がこれを対象にしていないため確認しています。セッション承認は、それを与えたチャットにのみ適用されます。",
	"승인이 수동으로 설정되어 있고 이 채팅이나 프로필의 저장된 승인이 이를 포함하지 않아 묻습니다. 세션 승인은 승인한 채팅에만 적용됩니다.",
	"Perguntado porque as aprovações estão em Manual e nenhuma aprovação salva para este chat ou perfil cobre isto. Uma aprovação de sessão cobre só o chat em que foi dada.",
	"Запрошено, потому что подтверждения работают в ручном режиме и ни одно сохранённое разрешение для этого чата или профиля это не покрывает. Разрешение на сеанс действует только в том чате, где оно дано.",
	"Onaylar Manuel olarak ayarlı olduğu ve bu sohbet ya da profil için kaydedilmiş hiçbir onay bunu kapsamadığı için soruldu. Oturum onayı yalnızca verildiği sohbeti kapsar.",
	"Запит, бо підтвердження працюють у ручному режимі й жоден збережений дозвіл для цього чату чи профілю цього не покриває. Дозвіл на сеанс діє лише в чаті, де його надано.",
	"之所以询问，是因为审批设为手动，且此聊天或配置文件没有已保存的审批涵盖此项。会话审批只适用于给出它的那个聊天。",
	"之所以詢問，是因為審批設為手動，且此聊天或設定檔沒有已儲存的審批涵蓋此項。工作階段審批只適用於給出它的那個聊天。",
}

// isStandardReason reports whether a reason says only that the approvals of Hermes are manual.
func isStandardReason(reason string) bool {
	return slices.Contains(standardReasons, reason)
}
