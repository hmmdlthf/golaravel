/// Flutter client for GoLaravel: offline sync (pkg/offline), per-tenant
/// features (pkg/features), the support chat (pkg/support) and its
/// walkthroughs (pkg/guide).
library;

export 'src/errors.dart';
export 'src/features.dart';
export 'src/guide/client.dart' show GuideClient;
export 'src/guide/marks.dart' show GuideMarks, GuideMarksScope, GuideMark;
export 'src/guide/models.dart'
    show GuideSwitch, GuideState, GuideControl, GuidePage, GuideStep, GuidePlan, GuideAction;
export 'src/guide/navigator.dart' show GuideNavigator, GuideRouteObserver;
export 'src/guide/overlay.dart' show GuideOverlay;
export 'src/guide/runner.dart' show GuideWalkRunner;
export 'src/guide/support_guide.dart' show SupportGuide;
export 'src/guide/target.dart' show GuideTarget, GuideStatus;
export 'src/guide/view.dart' show GuideView, GuideButton;
export 'src/loading/loading.dart' show AppLoading;
export 'src/offline/mirror.dart' show Mirror;
export 'src/offline/outbox.dart' show Outbox, OutboxEntry, OutboxFailure, OutboxReport;
export 'src/offline/store.dart'
    show OfflineStore, MemoryOfflineStore, OfflineAnswer, OfflineAnswers, connectionRestored, isUnreachable;
export 'src/storage.dart';
export 'src/support/chat.dart' show SupportChat, SupportSuggestion;
export 'src/support/chat_answer.dart' show SupportAnswerText;
export 'src/support/chat_thread.dart' show SupportTickMark;
export 'src/support/client.dart' show SupportClient;
export 'src/support/controller.dart' show SupportChatController, ChatEntry, EntryState, LimitProblem;
export 'src/support/events.dart'
    show TicketEvent, MessageEvent, TicketStateEvent, ResyncEvent, ReceiptsEvent, ConnectionEvent, SseEvent, parseSse;
export 'src/support/models.dart' 
    show
        SupportConfig,
        SupportMessage,
        SupportQuestion,
        SupportReceipts,
        SupportRequest,
        SupportTick,
        SupportTicket,
        SendResult,
        SupportWalk,
        RecordedAudio;
export 'src/support/texts.dart' show supportLanguages, supportText, supportStatus, isRtlLanguage;
export 'src/support/turn.dart'
    show SupportProgress, SupportStored, SupportStep, SupportText, SupportTextCleared, SupportTurn, SupportWork;
export 'src/support/voice.dart' show VoiceRecorder, VoicePlayer, audioMimeType;
export 'src/support/voice_plugins.dart' show PluginVoiceRecorder, PluginVoicePlayer;
export 'src/sync/client.dart' show SyncClient, SyncStatus, SyncState, DeviceInfo, LocalChange, SyncTable, SyncBatch;
export 'src/sync/crypto.dart' show EnvelopeError, sealEnvelope, openEnvelope, aad, Direction, Endpoint, DeviceKeyPair;
export 'src/sync/key_vault.dart'
    show DeviceKeyVault, PendingDeviceKey, SessionCipher, NativeKeyVault, SecretStore, SecureStorageSecretStore, MemorySecretStore, platformKeyVault;
export 'src/sync/hlc.dart' show Hlc, Clock;
export 'src/sync/store.dart' show LocalStore, applyLocal;
export 'src/sync/types.dart';
export 'src/sync/ulid.dart' show ulid;
export 'src/update/controller.dart' show AppUpdate, AppUpdateController, AppUpdateRouteObserver;
export 'src/update/view.dart' show AppNoticeAction, AppNoticeBar, AppUpdateGate;
