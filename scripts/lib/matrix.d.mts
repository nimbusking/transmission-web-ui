export interface MatrixDaemon {
  version: string;
  port: number;
  authPort: number | null;
  default: boolean;
  service: string;
  authService: string | null;
}

export interface RegressionMatrix {
  daemons: MatrixDaemon[];
  synocommunity: {
    previous: string;
    current: string;
  };
}

export function loadMatrix(): RegressionMatrix;
export function selectDaemons(mode?: string): MatrixDaemon[];
