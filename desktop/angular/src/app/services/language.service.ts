import { Injectable } from '@angular/core';

export type UiLanguage = 'en' | 'ar';

/**
 * User-selected presentation language for the Portmaster UI.
 * Kept separate from core/locale, which controls date/number formatting and
 * is managed by the core service.
 */
@Injectable({ providedIn: 'root' })
export class LanguageService {
  private readonly storageKey = 'portmaster.ui-language';
  private current: UiLanguage = this.readSavedLanguage();

  constructor() {
    this.applyDocumentLanguage();
  }

  get language(): UiLanguage {
    return this.current;
  }

  get isArabic(): boolean {
    return this.current === 'ar';
  }

  setLanguage(language: UiLanguage): void {
    if (language !== 'ar' && language !== 'en') {
      return;
    }
    this.current = language;
    try {
      window.localStorage.setItem(this.storageKey, language);
    } catch (error) {
      // The choice still applies for this session if storage is unavailable.
      console.warn('Could not save the UI language preference:', error);
    }
    this.applyDocumentLanguage();
  }

  private readSavedLanguage(): UiLanguage {
    try {
      return window.localStorage.getItem(this.storageKey) === 'ar' ? 'ar' : 'en';
    } catch {
      return 'en';
    }
  }

  private applyDocumentLanguage(): void {
    if (typeof document === 'undefined') {
      return;
    }
    document.documentElement.lang = this.current === 'ar' ? 'ar' : 'en';
    document.documentElement.dir = this.current === 'ar' ? 'rtl' : 'ltr';
    document.documentElement.dataset['uiLanguage'] = this.current;
  }
}
