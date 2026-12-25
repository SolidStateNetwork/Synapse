import React, { useEffect, useId, useState } from "react";
import { type TranslationKey, useI18n } from "../i18n";
import type {
  CartridgeCreateBody,
  LexiconDocView,
  LexiconUpdateBody,
  ProjectNodeAssignBody,
  Stage6AutonomyTier,
  Stage6LexiconMode,
  Stage6Visibility,
} from "../stage6Api";
import {
  STAGE6_AUTONOMY_TIERS,
  STAGE6_CARTRIDGE_PATTERN,
  STAGE6_LEXICON_DOCS,
  STAGE6_LEXICON_MODES,
  STAGE6_SLUG_PATTERN,
  buildCartridgeCreatePayload,
  buildLexiconUpdatePayload,
  buildProjectNodeAssignPayload,
} from "../stage6Helpers";
import { Stage6Input } from "./AutomationForms";

export interface AutomationProjectsSectionProps {
  projectId: string;
  visibility: Stage6Visibility;
  lexiconDocs: LexiconDocView[];
  busy: boolean;
  onSetVisibility: (vis: Stage6Visibility) => Promise<void>;
  onAssignNode: (body: ProjectNodeAssignBody) => Promise<boolean>;
  onCreateCartridge: (body: CartridgeCreateBody) => Promise<boolean>;
  onUpdateLexiconDoc: (body: LexiconUpdateBody) => Promise<boolean>;
}

// Card-only admin governance controls (renders no table elements).
export function AutomationProjectsSection({
  projectId,
  visibility,
  lexiconDocs,
  busy,
  onSetVisibility,
  onAssignNode,
  onCreateCartridge,
  onUpdateLexiconDoc,
}: AutomationProjectsSectionProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;

  const [visValue, setVisValue] = useState<Stage6Visibility>(visibility);
  const [nodeId, setNodeId] = useState("");
  const [nodeTier, setNodeTier] = useState<Stage6AutonomyTier>("TIER_2_WORKSPACE_JAIL");
  const [nodeApproval, setNodeApproval] = useState("");
  const [cartId, setCartId] = useState("");
  const [cartContent, setCartContent] = useState("");
  const [lexDocName, setLexDocName] = useState<string>(STAGE6_LEXICON_DOCS[0]);
  const [lexMode, setLexMode] = useState<Stage6LexiconMode>("overwrite");
  const [lexStart, setLexStart] = useState("");
  const [lexEnd, setLexEnd] = useState("");
  const [lexContent, setLexContent] = useState("");
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => { setVisValue(visibility); }, [visibility]);
  useEffect(() => {
    const found = lexiconDocs.find((d) => d.name === lexDocName);
    setLexContent(found ? found.content : "");
  }, [lexDocName, lexiconDocs]);
  useEffect(() => () => { setNodeApproval(""); }, []);

  return (
    <section className="syn-card" aria-labelledby={fid("gov-heading")}>
      <div className="syn-stack">
        <h3 id={fid("gov-heading")} className="syn-title">{t("stage6.gov_title")} — <span className="syn-mono syn-ref syn-project-id">{projectId}</span></h3>
        {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}

        <div className="syn-grid">
          <form
            className="syn-widget-tile"
            onSubmit={(ev) => {
              ev.preventDefault();
              setValError(null);
              void onSetVisibility(visValue);
            }}
          >
            <h4 className="syn-widget-title">{t("stage6.gov_visibility_title")}</h4>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("vis-mode")}>{t("stage6.gov_visibility_label")}</label>
              <select
                id={fid("vis-mode")}
                name="stage6_gov_visibility"
                className="syn-input"
                value={visValue}
                onChange={(ev) => setVisValue(ev.target.value as Stage6Visibility)}
              >
                <option value="private">private</option>
                <option value="public">public</option>
              </select>
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-sm syn-btn-primary" type="submit" disabled={busy}>
                {t("stage6.gov_visibility_save")}
              </button>
            </div>
          </form>

          <form
            className="syn-widget-tile"
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildProjectNodeAssignPayload(nodeId, nodeTier, nodeApproval);
              if (!built.ok) { setValError(built.errorKey); return; }
              setValError(null);
              setNodeApproval("");
              void onAssignNode(built.payload).then((ok) => { if (ok) setNodeId(""); });
            }}
          >
            <h4 className="syn-widget-title">{t("stage6.gov_node_title")}</h4>
            <Stage6Input id={fid("node-id")} name="stage6_gov_node_id" label={t("stage6.gov_node_id")} mono required pattern={STAGE6_SLUG_PATTERN} maxLength={64} value={nodeId} onChange={(e) => setNodeId(e.target.value)} />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("node-tier")}>{t("stage6.gov_node_tier")}</label>
              <select id={fid("node-tier")} name="stage6_gov_node_tier" className="syn-input syn-mono" value={nodeTier} onChange={(e) => setNodeTier(e.target.value as Stage6AutonomyTier)}>
                {STAGE6_AUTONOMY_TIERS.map((tier) => <option key={tier} value={tier}>{tier}</option>)}
              </select>
            </div>
            <Stage6Input id={fid("node-apr")} name="stage6_gov_node_approval" label={t("stage6.gov_node_approval")} mono maxLength={128} autoComplete="off" value={nodeApproval} onChange={(e) => setNodeApproval(e.target.value)} />
            <div className="syn-actions">
              <button className="syn-btn syn-btn-sm syn-btn-primary" type="submit" disabled={busy}>
                {t("stage6.gov_node_submit")}
              </button>
            </div>
          </form>

          <form
            className="syn-widget-tile"
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildCartridgeCreatePayload(cartId, cartContent);
              if (!built.ok) { setValError(built.errorKey); return; }
              setValError(null);
              void onCreateCartridge(built.payload).then((ok) => { if (ok) { setCartId(""); setCartContent(""); } });
            }}
          >
            <h4 className="syn-widget-title">{t("stage6.gov_cart_title")}</h4>
            <Stage6Input id={fid("cart-id")} name="stage6_gov_cart_id" label={t("stage6.gov_cart_id")} mono required pattern={STAGE6_CARTRIDGE_PATTERN} maxLength={64} value={cartId} onChange={(e) => setCartId(e.target.value)} />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("cart-md")}>{t("stage6.gov_cart_content")}</label>
              <textarea id={fid("cart-md")} name="stage6_gov_cart_content" className="syn-input syn-mono" rows={4} required value={cartContent} onChange={(e) => setCartContent(e.target.value)} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-sm syn-btn-primary" type="submit" disabled={busy}>
                {t("stage6.gov_cart_submit")}
              </button>
            </div>
          </form>
        </div>

        <form
          className="syn-widget-tile"
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildLexiconUpdatePayload(lexDocName, lexMode, lexContent, lexStart, lexEnd);
            if (!built.ok) { setValError(built.errorKey); return; }
            setValError(null);
            void onUpdateLexiconDoc(built.payload);
          }}
        >
          <h4 className="syn-widget-title">{t("stage6.gov_lex_title")}</h4>
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("lex-doc")}>{t("stage6.gov_lex_doc")}</label>
              <select id={fid("lex-doc")} name="stage6_gov_lex_doc" className="syn-input syn-mono" value={lexDocName} onChange={(e) => setLexDocName(e.target.value)}>
                {STAGE6_LEXICON_DOCS.map((doc) => <option key={doc} value={doc}>{doc}</option>)}
              </select>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("lex-mode")}>{t("stage6.gov_lex_mode")}</label>
              <select id={fid("lex-mode")} name="stage6_gov_lex_mode" className="syn-input syn-mono" value={lexMode} onChange={(e) => setLexMode(e.target.value as Stage6LexiconMode)}>
                {STAGE6_LEXICON_MODES.map((m) => <option key={m} value={m}>{m}</option>)}
              </select>
            </div>
            {lexMode === "replace_section" ? (
              <>
                <Stage6Input id={fid("lex-start")} name="stage6_gov_lex_start" label={t("stage6.gov_lex_start_marker")} mono value={lexStart} onChange={(e) => setLexStart(e.target.value)} />
                <Stage6Input id={fid("lex-end")} name="stage6_gov_lex_end" label={t("stage6.gov_lex_end_marker")} mono value={lexEnd} onChange={(e) => setLexEnd(e.target.value)} />
              </>
            ) : null}
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("lex-content")}>{t("stage6.gov_lex_content")}</label>
            <textarea id={fid("lex-content")} name="stage6_gov_lex_content" className="syn-input syn-mono" rows={6} value={lexContent} onChange={(e) => setLexContent(e.target.value)} />
          </div>
          <div className="syn-actions">
            <button className="syn-btn syn-btn-sm syn-btn-primary" type="submit" disabled={busy}>
              {t("stage6.gov_lex_submit")}
            </button>
          </div>
        </form>
      </div>
    </section>
  );
}
