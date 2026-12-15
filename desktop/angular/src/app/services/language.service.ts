import { registerLocaleData } from '@angular/common';
import localeAr from '@angular/common/locales/ar';
import { Injectable } from '@angular/core';
import { NzI18nService, ar_EG, en_GB } from 'ng-zorro-antd/i18n';
import { BehaviorSubject } from 'rxjs';
import { AR_TRANSLATIONS } from '../../i18n/ar';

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
  private readonly languageSubject = new BehaviorSubject<UiLanguage>(this.current);
  readonly language$ = this.languageSubject.asObservable();

  constructor(private readonly nzI18nService: NzI18nService) {
    this.applyDocumentLanguage();
  }

  get language(): UiLanguage {
    return this.current;
  }

  get isArabic(): boolean {
    return this.current === 'ar';
  }

  translate(source: string | null | undefined): string {
    if (!source || !this.isArabic) {
      return source ?? '';
    }
    return AR_TRANSLATIONS[source] ?? source;
  }

  setLanguage(language: UiLanguage): void {
    if (language !== 'ar' && language !== 'en') {
      return;
    }
    if (this.current === language) {
      return;
    }
    this.current = language;
    this.languageSubject.next(language);
    let preferenceSaved = true;
    try {
      window.localStorage.setItem(this.storageKey, language);
    } catch (error) {
      // The choice still applies for this session if storage is unavailable.
      preferenceSaved = false;
      console.warn('Could not save the UI language preference:', error);
    }
    this.applyDocumentLanguage();
    if (!preferenceSaved) {
      if (language === 'ar') {
        registerLocaleData(localeAr);
      }
      this.nzI18nService.setLocale(language === 'ar' ? ar_EG : en_GB);
    }
    if (preferenceSaved && typeof window !== 'undefined') {
      this.reloadPage();
    }
  }

  private reloadPage(): void {
    window.location.reload();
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
