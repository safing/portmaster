import { NgModule } from "@angular/core";
import { BytesPipe } from "./bytes.pipe";
import { TimeAgoPipe } from "./time-ago.pipe";
import { ToAppProfilePipe } from "./to-profile.pipe";
import { DurationPipe } from "./duration.pipe";
import { RoundPipe } from "./round.pipe";
import { ToSecondsPipe } from "./to-seconds.pipe";
import { PortmasterTranslatePipe } from "../../services/translate.pipe";

@NgModule({
  declarations: [
    PortmasterTranslatePipe,
    TimeAgoPipe,
    BytesPipe,
    ToAppProfilePipe,
    DurationPipe,
    RoundPipe,
    ToSecondsPipe
  ],
  exports: [
    PortmasterTranslatePipe,
    TimeAgoPipe,
    BytesPipe,
    ToAppProfilePipe,
    DurationPipe,
    RoundPipe,
    ToSecondsPipe
  ]
})
export class CommonPipesModule { }
